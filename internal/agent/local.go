package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ayushpatil0810/forge/internal/audit"
	"github.com/ayushpatil0810/forge/internal/llm"
	"github.com/ayushpatil0810/forge/internal/llm/retry"
	"github.com/ayushpatil0810/forge/internal/permission"
	"github.com/ayushpatil0810/forge/internal/policy"
	"github.com/ayushpatil0810/forge/internal/redact"
	"github.com/ayushpatil0810/forge/internal/tools"
)

const (
	defaultMaxTurns         = 40
	defaultMaxRepeatedCalls = 3
	maxToolOutput           = 30_000 // bytes returned to the model per tool call
)

// NewLocal returns an in-process Session.
func NewLocal(cfg Config) Session {
	if cfg.MaxTurns <= 0 {
		cfg.MaxTurns = defaultMaxTurns
	}
	if cfg.MaxRepeatedCalls <= 0 {
		cfg.MaxRepeatedCalls = defaultMaxRepeatedCalls
	}
	if cfg.Tier1Threshold <= 0 {
		cfg.Tier1Threshold = 0.60
	}
	if cfg.Tier2Threshold <= 0 {
		cfg.Tier2Threshold = 0.80
	}
	if cfg.EmergencyThreshold <= 0 {
		cfg.EmergencyThreshold = 0.92
	}
	if cfg.KeepRecentTurns <= 0 {
		cfg.KeepRecentTurns = 6
	}
	if cfg.SummaryMaxTokens <= 0 {
		cfg.SummaryMaxTokens = 1500
	}
	if cfg.Tools == nil {
		cfg.Tools = tools.NewRegistry()
	}
	if cfg.Price == (llm.PriceInfo{}) && cfg.Provider != nil {
		cfg.Price = llm.ResolvePriceInfo(cfg.Provider.Name(), "", 0, 0)
	}
	autoCompact := !cfg.NoAutoCompact
	id := cfg.ID
	if id == "" {
		id = fmt.Sprintf("s_%d", time.Now().UnixNano())
	}
	history := make([]llm.Message, len(cfg.History))
	var seq atomic.Int64
	for i := range history {
		history[i] = redactMessage(cfg.History[i])
		if history[i].ID == "" {
			history[i].ID = fmt.Sprintf("msg_%d_%d", time.Now().UnixNano(), seq.Add(1))
		}
	}
	cfg.History = nil
	compactions := make([]CompactionRecord, len(cfg.Compactions))
	copy(compactions, cfg.Compactions)
	lifetime, endLifetime := context.WithCancel(context.Background())

	return &local{
		id:              id,
		cfg:             cfg,
		autoCompact:     autoCompact,
		events:          make(chan Event, 256),
		closed:          make(chan struct{}),
		lifetime:        lifetime,
		endLifetime:     endLifetime,
		pending:         map[string]chan approvalResponse{},
		always:          map[string]bool{},
		history:         history,
		compactions:     compactions,
		calibratedRatio: 0.25,
		budget:          NewBudgetTracker(cfg.MaxCostBudget, cfg.MaxTokensBudget),
		contextUsage: ContextUsagePayload{
			Window: cfg.ContextWindow,
			Known:  cfg.ContextWindow > 0,
		},
		usage: cfg.InitialUsage,
	}
}

type approvalResponse struct {
	decision Decision
	feedback string
}

type local struct {
	id          string
	cfg         Config
	events      chan Event
	closed      chan struct{}
	lifetime    context.Context
	endLifetime context.CancelFunc
	seq         atomic.Int64
	wg          sync.WaitGroup

	mu              sync.Mutex // guards the fields below
	mutatingMu      sync.Mutex // ensures bash, edit_file, write_file never run concurrently
	running         bool
	isClosed        bool
	cancel          context.CancelFunc
	pending         map[string]chan approvalResponse
	always          map[string]bool
	usage           UsageUpdatedPayload
	contextUsage    ContextUsagePayload
	calibratedRatio float64
	autoCompact     bool
	budget          *BudgetTracker
	budgetExceeded  bool
	closeOnce       sync.Once

	history      []llm.Message // full uncompacted transcript for the life of the session (Amendment E)
	historyStore HistoryStore
	compactions  []CompactionRecord // records of all compactions applied to build model view

	checkpointTakenInTurn bool
	auditWarned           bool
}

func (s *local) ID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.id
}

func (s *local) PolicySet() *policy.PolicySet { return s.cfg.PolicySet }

func (s *local) SetHistoryStore(store HistoryStore) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.historyStore = store
}

func (s *local) persistHistory(ctx context.Context, msg llm.Message, assistantID string, result ToolFinishedPayload) {
	s.mu.Lock()
	store, sessionID := s.historyStore, s.id
	s.mu.Unlock()
	if store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := store.SaveHistory(ctx, sessionID, msg, assistantID, result); err != nil {
		s.emit(Event{Type: EventNotice, Notice: "Could not persist conversation history: " + redact.Redact(err.Error())})
	}
}

func (s *local) Events() <-chan Event { return s.events }

func (s *local) Send(ctx context.Context, prompt string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.isClosed {
		return ErrClosed
	}
	if s.running {
		return ErrBusy
	}
	if ctx == nil {
		ctx = context.Background()
	}
	turnCtx, cancel := context.WithCancel(ctx)
	s.running, s.cancel = true, cancel
	s.wg.Add(1)
	go s.runTurn(turnCtx, cancel, prompt)
	return nil
}

func (s *local) Cancel() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
}

func (s *local) Usage() Usage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.usage
}

func (s *local) ContextUsage() ContextUsage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.contextUsage
}

func (s *local) SetBudget(maxCost float64, maxTokens int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if maxCost < 0 || math.IsNaN(maxCost) || math.IsInf(maxCost, 0) || maxTokens < 0 || (maxCost == 0 && maxTokens == 0) {
		return errors.New("enter a positive, finite budget")
	}
	if maxCost > 0 && !s.cfg.Price.Known {
		return errors.New("cannot set a cost budget for a model with unknown pricing")
	}
	if err := s.budget.SetBudget(maxCost, maxTokens); err != nil {
		return err
	}
	s.budgetExceeded = false
	if s.cfg.AuditLogger != nil {
		_ = s.cfg.AuditLogger.Log(context.Background(), s.id, "budget_raised", "user", fmt.Sprintf("max_cost: $%.2f, max_tokens: %d", maxCost, maxTokens), "allow", "user", nil, nil, "")
	}
	return nil
}

func (s *local) History() []llm.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]llm.Message, len(s.history))
	for i, m := range s.history {
		cp[i] = cloneMessage(m)
	}
	return cp
}

func (s *local) ModelView() []llm.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return BuildModelView(s.history, s.compactions)
}

func (s *local) UncompactAfter(targetTime time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var kept []CompactionRecord
	for _, c := range s.compactions {
		if !c.CreatedAt.After(targetTime) {
			kept = append(kept, c)
		}
	}
	s.compactions = kept

	if s.cfg.SessionStore != nil {
		if ds, ok := s.cfg.SessionStore.(interface {
			DiscardCompactionsAfter(ctx context.Context, sessionID string, after time.Time) error
		}); ok {
			_ = ds.DiscardCompactionsAfter(context.Background(), s.id, targetTime)
		}
	}

	toolSpecs := []llm.ToolSpec{}
	if s.cfg.Tools != nil {
		toolSpecs = s.cfg.Tools.Specs()
	}
	viewAfter := BuildModelView(s.history, s.compactions)
	charsAfter := EstimateChars(viewAfter, s.cfg.System, toolSpecs)
	tokensAfter := int(float64(charsAfter) * s.calibratedRatio)
	s.contextUsage.Used = tokensAfter
	if s.contextUsage.Window > 0 {
		s.contextUsage.Percent = (tokensAfter * 100) / s.contextUsage.Window
	}

	return nil
}

func (s *local) buildModelView() []llm.Message {
	return BuildModelView(s.history, s.compactions)
}

func (s *local) Compact(ctx context.Context, focusText ...string) error {
	s.mu.Lock()
	if s.isClosed {
		s.mu.Unlock()
		return ErrClosed
	}
	if s.running {
		s.mu.Unlock()
		return ErrBusy
	}
	s.wg.Add(1)
	defer s.wg.Done()
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.lifetime, cancel)
	defer stop()
	focus := ""
	if len(focusText) > 0 {
		focus = focusText[0]
	}
	err := ctx.Err()
	if err == nil {
		err = s.compactLocked(ctx, 2, "manual", focus)
	}
	s.mu.Unlock()
	finished := Event{Type: EventManualCompactionDone}
	if errors.Is(err, context.Canceled) || ctx.Err() == context.Canceled {
		finished.Done = &DonePayload{Reason: "cancelled"}
	} else if err != nil {
		finished.Err = &ErrorPayload{Message: RedactSecrets(err.Error())}
	}
	s.emit(finished)
	return err
}

func (s *local) compactLocked(ctx context.Context, requestedTier int, reason string, focusText string) error {
	currentView := BuildModelView(s.history, s.compactions)
	boundary := FindTurnBoundary(currentView, s.cfg.KeepRecentTurns)
	if boundary <= 0 {
		return nil
	}

	toolSpecs := s.cfg.Tools.Specs()
	charsBefore := EstimateChars(currentView, s.cfg.System, toolSpecs)
	tokensBefore := int(float64(charsBefore) * s.calibratedRatio)

	s.emit(Event{
		Type: EventCompactionStarted,
		CompactionStart: &CompactionStartedPayload{
			Tier:   requestedTier,
			Reason: reason,
		},
	})

	tracker := s.cfg.Tools.Tracker()
	targetTokens := 0
	if s.contextUsage.Window > 0 {
		targetTokens = int(s.cfg.Tier1Threshold * float64(s.contextUsage.Window))
	}

	t1Summary, clearedCount := IdentifyToolOutputsToClear(currentView, boundary, tracker, targetTokens, s.calibratedRatio, tokensBefore)
	if clearedCount > 0 {
		t1JSON, _ := json.Marshal(t1Summary)
		firstID := ""
		lastID := ""
		if len(currentView) > 0 {
			firstID = currentView[0].ID
		}
		if boundary > 0 && boundary <= len(currentView) {
			lastID = currentView[boundary-1].ID
		}
		rec := CompactionRecord{
			ID:             fmt.Sprintf("cmp_t1_%d", time.Now().UnixNano()),
			SessionID:      s.id,
			Tier:           1,
			Summary:        string(t1JSON),
			FirstMessageID: firstID,
			LastMessageID:  lastID,
			TokensBefore:   tokensBefore,
			TokensAfter:    tokensBefore,
			CreatedAt:      time.Now().UTC(),
		}
		s.compactions = append(s.compactions, rec)
		if s.cfg.SessionStore != nil {
			if err := s.cfg.SessionStore.SaveCompaction(ctx, rec); err != nil {
				s.compactions = s.compactions[:len(s.compactions)-1]
				s.emit(Event{
					Type: EventCompactionFinished,
					CompactionDone: &CompactionFinishedPayload{
						Tier:  1,
						OK:    false,
						Error: err.Error(),
					},
				})
				return err
			}
		}
	}

	if requestedTier < 2 {
		viewAfter := BuildModelView(s.history, s.compactions)
		charsAfter := EstimateChars(viewAfter, s.cfg.System, toolSpecs)
		tokensAfter := int(float64(charsAfter) * s.calibratedRatio)
		s.contextUsage.Used = tokensAfter
		if s.contextUsage.Window > 0 {
			s.contextUsage.Percent = (tokensAfter * 100) / s.contextUsage.Window
		}
		contextUsage := s.contextUsage
		s.emit(Event{Type: EventContextUsageUpdated, ContextUsage: &contextUsage})
		s.emit(Event{
			Type: EventCompactionFinished,
			CompactionDone: &CompactionFinishedPayload{
				Tier:         1,
				TokensBefore: tokensBefore,
				TokensAfter:  tokensAfter,
				SummaryChars: 0,
				OK:           true,
			},
		})
		return nil
	}

	// Tier 2: Summarization
	currentView = BuildModelView(s.history, s.compactions)
	boundary = FindTurnBoundary(currentView, s.cfg.KeepRecentTurns)
	if boundary <= 0 {
		return nil
	}

	var summary string
	var usage *llm.Usage
	err := s.budget.CheckPreCall(s.cfg.Price.Known)
	if err != nil {
		s.budgetExceeded = true
	} else {
		summary, usage, err = GenerateSummary(ctx, s.cfg.Provider, currentView, boundary, s.cfg.SummaryMaxTokens, focusText)
		if usage != nil || err == nil || summary != "" {
			s.recordUsage(usage, true)
		}
	}
	if err != nil {
		s.emit(Event{
			Type:   EventNotice,
			Notice: fmt.Sprintf("Context summarization failed (%v); keeping cleared tool outputs only", err),
		})
		viewAfter := BuildModelView(s.history, s.compactions)
		charsAfter := EstimateChars(viewAfter, s.cfg.System, toolSpecs)
		tokensAfter := int(float64(charsAfter) * s.calibratedRatio)
		s.contextUsage.Used = tokensAfter
		if s.contextUsage.Window > 0 {
			s.contextUsage.Percent = (tokensAfter * 100) / s.contextUsage.Window
		}
		contextUsage := s.contextUsage
		s.emit(Event{Type: EventContextUsageUpdated, ContextUsage: &contextUsage})
		s.emit(Event{
			Type: EventCompactionFinished,
			CompactionDone: &CompactionFinishedPayload{
				Tier:         1,
				TokensBefore: tokensBefore,
				TokensAfter:  tokensAfter,
				SummaryChars: 0,
				OK:           false,
				Error:        err.Error(),
			},
		})

		if s.contextUsage.Window > 0 && tokensAfter >= int(s.cfg.EmergencyThreshold*float64(s.contextUsage.Window)) {
			return fmt.Errorf("context length %d exceeds emergency threshold (92%%) and automatic summarization was unavailable: %w", tokensAfter, err)
		}
		return nil
	}

	firstID := ""
	lastID := ""
	if len(currentView) > 0 {
		firstID = currentView[0].ID
	}
	if boundary > 0 && boundary <= len(currentView) {
		lastID = currentView[boundary-1].ID
	}

	rec := CompactionRecord{
		ID:             fmt.Sprintf("cmp_t2_%d", time.Now().UnixNano()),
		SessionID:      s.id,
		Tier:           2,
		Summary:        summary,
		FirstMessageID: firstID,
		LastMessageID:  lastID,
		TokensBefore:   tokensBefore,
		TokensAfter:    0,
		CreatedAt:      time.Now().UTC(),
	}

	s.compactions = append(s.compactions, rec)

	viewAfter := BuildModelView(s.history, s.compactions)
	charsAfter := EstimateChars(viewAfter, s.cfg.System, toolSpecs)
	tokensAfter := int(float64(charsAfter) * s.calibratedRatio)
	rec.TokensAfter = tokensAfter

	if s.cfg.SessionStore != nil {
		if err := s.cfg.SessionStore.SaveCompaction(ctx, rec); err != nil {
			s.compactions = s.compactions[:len(s.compactions)-1]
			s.emit(Event{
				Type: EventCompactionFinished,
				CompactionDone: &CompactionFinishedPayload{
					Tier:  2,
					OK:    false,
					Error: err.Error(),
				},
			})
			return err
		}
	}

	s.contextUsage.Used = tokensAfter
	if s.contextUsage.Window > 0 {
		s.contextUsage.Percent = (tokensAfter * 100) / s.contextUsage.Window
	}

	contextUsage := s.contextUsage
	s.emit(Event{Type: EventContextUsageUpdated, ContextUsage: &contextUsage})
	s.emit(Event{
		Type: EventCompactionFinished,
		CompactionDone: &CompactionFinishedPayload{
			Tier:         2,
			TokensBefore: tokensBefore,
			TokensAfter:  tokensAfter,
			SummaryChars: len(summary),
			OK:           true,
		},
	})
	return nil
}

func (s *local) Mode() permission.Mode {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.Policy.Mode
}

func (s *local) SetMode(m permission.Mode) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg.Policy.Mode = m
}

func (s *local) Checkpointer() Checkpointer {
	return s.cfg.Checkpointer
}

func (s *local) SetProvider(p llm.Provider, window int, price llm.PriceInfo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.setProvider(p, window, price, s.history, s.compactions)
}

func (s *local) setProvider(p llm.Provider, window int, price llm.PriceInfo, history []llm.Message, compactions []CompactionRecord) error {
	if s.isClosed {
		return ErrClosed
	}
	if s.running {
		return ErrBusy
	}
	_, maxCost, _, _, _ := s.budget.Snapshot()
	if maxCost > 0 && !price.Known {
		return errors.New("cannot select a model with unknown pricing while a cost budget is active")
	}
	used := EstimateChars(BuildModelView(history, compactions), s.cfg.System, s.cfg.Tools.Specs()) / 4
	if window > 0 && used > window {
		return fmt.Errorf("session history exceeds model context window (%d > %d tokens)", used, window)
	}
	s.cfg.Provider = p
	s.cfg.Price = price
	s.contextUsage = ContextUsage{Window: window, Known: window > 0, Used: used}
	if window > 0 {
		s.contextUsage.Percent = used * 100 / window
	}
	s.calibratedRatio = 0.25
	return nil
}

func (s *local) Resume(state ResumeState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if state.Provider == nil {
		state.Provider, state.ContextWindow, state.Price = s.cfg.Provider, s.contextUsage.Window, s.cfg.Price
	}
	if err := s.setProvider(state.Provider, state.ContextWindow, state.Price, state.History, state.Compactions); err != nil {
		return err
	}
	s.id = state.ID
	s.history = make([]llm.Message, len(state.History))
	for i, msg := range state.History {
		if msg.ID == "" {
			msg.ID = fmt.Sprintf("msg_%d_%d", time.Now().UnixNano(), s.seq.Add(1))
		}
		s.history[i] = redactMessage(msg)
	}
	s.compactions = append([]CompactionRecord(nil), state.Compactions...)
	s.usage = state.Usage
	s.always = make(map[string]bool)
	if s.cfg.Policy.Mode != permission.ModePlan {
		s.cfg.Policy.Mode = permission.ModeDefault
	}
	s.cfg.Tools.Tracker().Reset()
	return nil
}

func (s *local) Close() {
	s.closeOnce.Do(func() {
		s.endLifetime()
		s.mu.Lock()
		s.isClosed = true
		if s.cancel != nil {
			s.cancel()
		}
		s.mu.Unlock()
		close(s.closed) // unblocks any emit or await stuck on a stalled consumer
		s.wg.Wait()
		close(s.events)
	})
}

func (s *local) Respond(id string, d Decision, feedback ...string) error {
	s.mu.Lock()
	ch, ok := s.pending[id]
	delete(s.pending, id)
	s.mu.Unlock()
	if !ok {
		return ErrUnknownApproval
	}
	fb := ""
	if len(feedback) > 0 {
		fb = feedback[0]
	}
	ch <- approvalResponse{decision: d, feedback: fb} // buffered(1): never blocks
	return nil
}

// emit delivers an event, giving up only if the session is closed.
func (s *local) emit(ev Event) {
	if ev.Err != nil {
		clean := *ev.Err
		clean.Message = redact.Redact(clean.Message)
		ev.Err = &clean
	}
	if ev.CompactionDone != nil {
		clean := *ev.CompactionDone
		clean.Error = redact.Redact(clean.Error)
		ev.CompactionDone = &clean
	}
	ev.Notice = redact.Redact(ev.Notice)
	ev.Seq = s.seq.Add(1)
	select {
	case s.events <- ev:
	case <-s.closed:
	}
}

func (s *local) runTurn(ctx context.Context, cancel context.CancelFunc, prompt string) {
	defer s.wg.Done()
	s.mu.Lock()
	s.checkpointTakenInTurn = false
	s.mu.Unlock()
	final := s.loop(ctx, prompt)
	cancel()
	// Mark idle BEFORE the terminal event so a frontend can Send as soon as it sees it.
	s.mu.Lock()
	s.running, s.cancel = false, nil
	s.mu.Unlock()
	s.emit(final)
}

// loop is the agent loop: model -> tools -> model ... until no tool calls or stopped.
func (s *local) loop(ctx context.Context, prompt string) Event {
	s.mu.Lock()
	userMsg := llm.Message{
		ID:   fmt.Sprintf("msg_%d_%d", time.Now().UnixNano(), s.seq.Add(1)),
		Role: llm.RoleUser,
		Text: redact.Redact(prompt),
	}
	s.history = append(s.history, userMsg)
	s.mu.Unlock()
	s.persistHistory(ctx, userMsg, "", ToolFinishedPayload{})

	var lastToolCallsSig string
	var consecutiveRepeats int
	failingCmdCounts := make(map[string]int)
	var lastEditKey string
	var reactiveDone bool

	for turn := 0; turn < s.cfg.MaxTurns; turn++ {
		// Budget check before calling model
		s.mu.Lock()
		if s.budgetExceeded || s.budget.CheckPreCall(s.cfg.Price.Known) != nil {
			s.budgetExceeded = true
			s.mu.Unlock()
			return Event{Type: EventDone, Done: &DonePayload{Reason: "budget_exceeded"}}
		}

		// Auto-compaction check before model call (Amendment E: operates on model view)
		toolSpecs := s.cfg.Tools.Specs()
		currentView := s.buildModelView()
		chars := EstimateChars(currentView, s.cfg.System, toolSpecs)
		estTokens := int(float64(chars) * s.calibratedRatio)
		s.contextUsage.Used = estTokens
		if s.contextUsage.Window > 0 {
			s.contextUsage.Percent = (estTokens * 100) / s.contextUsage.Window
		}

		var compactErr error
		if s.autoCompact && s.contextUsage.Window > 0 {
			if estTokens >= int(s.cfg.EmergencyThreshold*float64(s.contextUsage.Window)) {
				compactErr = s.compactLocked(ctx, 2, "emergency", "")
			} else if estTokens >= int(s.cfg.Tier2Threshold*float64(s.contextUsage.Window)) {
				_ = s.compactLocked(ctx, 2, "tier2_threshold", "")
			} else if estTokens >= int(s.cfg.Tier1Threshold*float64(s.contextUsage.Window)) {
				_ = s.compactLocked(ctx, 1, "tier1_threshold", "")
			}
		}
		if s.budgetExceeded {
			s.mu.Unlock()
			return Event{Type: EventDone, Done: &DonePayload{Reason: "budget_exceeded"}}
		}
		if compactErr != nil {
			s.mu.Unlock()
			return Event{
				Type: EventError,
				Err: &ErrorPayload{
					Code:     ErrCodeContextLength,
					Message:  compactErr.Error(),
					Guidance: "Conversation length reached emergency threshold (92%) and automatic summarization was unavailable. Start a new session or switch models.",
				},
			}
		}
		modelView := s.buildModelView()
		s.mu.Unlock()

		msg, err := s.streamModel(ctx, modelView)
		if ctx.Err() != nil {
			return Event{Type: EventDone, Done: &DonePayload{Reason: "cancelled"}}
		}
		if err != nil {
			s.mu.Lock()
			exceeded := s.budgetExceeded
			s.mu.Unlock()
			if exceeded {
				return Event{Type: EventDone, Done: &DonePayload{Reason: "budget_exceeded"}}
			}
			code, guidance := ClassifyError(err)
			// Reactive compaction on context length error: compact once and retry once! Never loop.
			if code == ErrCodeContextLength && !reactiveDone {
				reactiveDone = true
				s.emit(Event{Type: EventNotice, Notice: "Context length exceeded. Running reactive compaction and retrying..."})
				s.mu.Lock()
				compactErr := s.compactLocked(ctx, 2, "reactive", "")
				if s.budgetExceeded {
					s.mu.Unlock()
					return Event{Type: EventDone, Done: &DonePayload{Reason: "budget_exceeded"}}
				}
				retriedView := s.buildModelView()
				s.mu.Unlock()
				if compactErr == nil {
					msg, err = s.streamModel(ctx, retriedView)
					if err != nil {
						code, guidance = ClassifyError(err)
					}
				}
			}
			if err != nil {
				s.mu.Lock()
				exceeded := s.budgetExceeded
				s.mu.Unlock()
				if exceeded {
					return Event{Type: EventDone, Done: &DonePayload{Reason: "budget_exceeded"}}
				}
				return Event{
					Type: EventError,
					Err: &ErrorPayload{
						Code:      code,
						Message:   RedactSecrets(err.Error()),
						Guidance:  guidance,
						Retryable: code == ErrCodeRateLimit || code == ErrCodeNetwork,
					},
				}
			}
		}

		s.mu.Lock()
		if msg.ID == "" {
			msg.ID = fmt.Sprintf("msg_%d_%d", time.Now().UnixNano(), s.seq.Add(1))
		}
		if s.budgetExceeded {
			// Tool requests never executed after a budget stop must not be sent back on resume.
			msg.ToolCalls = nil
		}
		s.history = append(s.history, redactMessage(msg))
		exceeded := s.budgetExceeded
		s.mu.Unlock()
		s.persistHistory(ctx, msg, "", ToolFinishedPayload{})
		if exceeded {
			return Event{Type: EventDone, Done: &DonePayload{Reason: "budget_exceeded"}}
		}

		if len(msg.ToolCalls) == 0 {
			return Event{Type: EventDone, Done: &DonePayload{Reason: "completed"}}
		}

		// Loop guard A-5: detect repeated identical calls.
		var sig strings.Builder
		for _, tc := range msg.ToolCalls {
			sig.WriteString(tc.Name)
			sig.WriteString(":")
			sig.Write(tc.Input)
			sig.WriteString(";")
		}
		currentSig := sig.String()
		if currentSig == lastToolCallsSig {
			consecutiveRepeats++
			if consecutiveRepeats >= s.cfg.MaxRepeatedCalls {
				return Event{
					Type: EventError,
					Err: &ErrorPayload{
						Code:      "runaway_loop",
						Message:   fmt.Sprintf("detected runaway loop: %d consecutive identical calls", consecutiveRepeats),
						Guidance:  "Agent loop guard interrupted execution to prevent excessive API costs.",
						Retryable: false,
					},
				}
			}
		} else {
			lastToolCallsSig = currentSig
			consecutiveRepeats = 1
		}

		// Always append one result per call, even when cancelled, or the
		// history becomes invalid for the next request.
		for _, call := range msg.ToolCalls {
			resMsg, finished := s.runToolCall(ctx, call)
			if resMsg.ID == "" {
				resMsg.ID = fmt.Sprintf("msg_%d_%d", time.Now().UnixNano(), s.seq.Add(1))
			}
			s.mu.Lock()
			s.history = append(s.history, resMsg)
			s.mu.Unlock()
			s.persistHistory(ctx, resMsg, msg.ID, finished)

			// Fix loop stall guard: if bash fails 3 times with the exact same file content, abort
			if call.Name == "bash" && resMsg.IsError {
				var bArgs struct {
					Command string `json:"command"`
				}
				_ = json.Unmarshal(call.Input, &bArgs)
				key := bArgs.Command + "@" + lastEditKey
				failingCmdCounts[key]++
				if failingCmdCounts[key] >= 3 {
					return Event{
						Type: EventError,
						Err: &ErrorPayload{
							Code:      "fix_loop_stalled",
							Message:   fmt.Sprintf("detected stalled fix loop: command %q failed 3 times with identical file edits", bArgs.Command),
							Guidance:  "The fix loop stalled because repeated attempts failed to fix the error. Review the test failure and code manually.",
							Retryable: false,
						},
					}
				}
			}
			if (call.Name == "edit_file" || call.Name == "write_file") && !resMsg.IsError {
				lastEditKey = string(call.Input)
			}
		}
		if ctx.Err() != nil {
			return Event{Type: EventDone, Done: &DonePayload{Reason: "cancelled"}}
		}
	}
	return Event{
		Type: EventError,
		Err: &ErrorPayload{
			Code:      "max_turns",
			Message:   fmt.Sprintf("stopped after %d model calls (MaxTurns)", s.cfg.MaxTurns),
			Guidance:  "Reached maximum conversation turns limit. Adjust max_turns in configuration if more turns are needed.",
			Retryable: false,
		},
	}
}

func (s *local) streamModel(ctx context.Context, messages []llm.Message) (_ llm.Message, err error) {
	retryCtx := retry.ContextWithOnRetry(ctx, func(attempt, maxAttempts int, delay time.Duration, err error) {
		redactedErr := ""
		if err != nil {
			redactedErr = RedactSecrets(err.Error())
		}
		s.emit(Event{
			Type: EventRetryScheduled,
			Retry: &RetryScheduledPayload{
				Attempt:     attempt,
				MaxAttempts: maxAttempts,
				DelayMs:     delay.Milliseconds(),
				Error:       redactedErr,
			},
		})
	})

	s.mu.Lock()
	if err := s.budget.CheckPreCall(s.cfg.Price.Known); err != nil {
		s.budgetExceeded = true
		s.mu.Unlock()
		return llm.Message{}, err
	}
	s.mu.Unlock()

	ch, err := s.cfg.Provider.Stream(retryCtx, llm.Request{
		System:    redact.Redact(s.cfg.System),
		Messages:  messages,
		Tools:     s.cfg.Tools.Specs(),
		MaxTokens: s.cfg.MaxTokens,
	})
	if err != nil {
		return llm.Message{}, err
	}
	msg := llm.Message{Role: llm.RoleAssistant}
	var text strings.Builder
	var usage *llm.Usage
	var started bool
	defer func() {
		if usage == nil && err != nil && !started {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.recordUsage(usage, false)
		if usage != nil && usage.InputTokens >= 0 {
			chars := EstimateChars(messages, s.cfg.System, s.cfg.Tools.Specs())
			if chars > 0 && usage.InputTokens > 0 {
				s.calibratedRatio = float64(usage.InputTokens) / float64(chars)
			}
			s.contextUsage.Used = usage.InputTokens
			if s.contextUsage.Window > 0 {
				s.contextUsage.Percent = usage.InputTokens * 100 / s.contextUsage.Window
			}
			current := s.contextUsage
			s.emit(Event{Type: EventContextUsageUpdated, ContextUsage: &current})
		}
	}()
	tokens := redact.NewStream(func(chunk string) {
		text.WriteString(chunk)
		s.emit(Event{Type: EventTokenDelta, Token: &TokenDeltaPayload{Text: chunk}})
	})
	thinking := redact.NewStream(func(chunk string) {
		s.emit(Event{Type: EventThinkingDelta, Thinking: &ThinkingDeltaPayload{Thinking: chunk}})
	})
	for ev := range ch {
		switch ev.Type {
		case llm.StreamText:
			started = true
			tokens.Write(ev.Text)
		case llm.StreamThinking:
			started = true
			thinking.Write(ev.Text)
		case llm.StreamToolCall:
			if ev.ToolCall != nil {
				started = true
				call := *ev.ToolCall
				call.ID = redactID(call.ID)
				msg.ToolCalls = append(msg.ToolCalls, call)
			}
		case llm.StreamUsage:
			if ev.Usage != nil {
				latest := *ev.Usage
				usage = &latest
			}
		case llm.StreamError:
			thinking.Flush()
			tokens.Flush()
			return msg, ev.Err
		}
	}
	thinking.Flush()
	tokens.Flush()
	msg.Text = text.String()
	return msg, nil
}

// recordUsage accounts for one response. The caller holds s.mu.
func (s *local) recordUsage(report *llm.Usage, compaction bool) {
	price := s.cfg.Price
	var input, output int
	unpriced := !price.Known
	if report == nil {
		unpriced = unpriced || price.InputPrice > 0 || price.OutputPrice > 0
	} else {
		input, output = max(0, report.InputTokens), max(0, report.OutputTokens)
		unpriced = unpriced || report.InputTokens < 0 || report.OutputTokens < 0
	}
	if input == 0 && output == 0 && !unpriced {
		return
	}
	cost := price.Cost(input, output)
	unpriced = unpriced || math.IsInf(cost+s.usage.Cost, 0) || math.IsNaN(cost)
	if unpriced {
		cost = 0
		s.usage.UnpricedCalls++
		if compaction {
			s.usage.UnpricedCompactions++
		}
	}
	s.usage.InputTokens += input
	s.usage.OutputTokens += output
	s.usage.Cost += cost
	if compaction {
		s.usage.CompactionTokens += input + output
		s.usage.CompactionCost += cost
	}
	if exceeded, notice := s.budget.RecordUsage(input, output, cost, unpriced, compaction); exceeded || notice != "" {
		s.budgetExceeded = s.budgetExceeded || exceeded
		if notice != "" {
			s.emit(Event{Type: EventNotice, Notice: notice})
		}
	}
	current := s.usage
	s.emit(Event{Type: EventUsageUpdated, Usage: &current})
}

func (s *local) runToolCall(ctx context.Context, c llm.ToolCall) (llm.Message, ToolFinishedPayload) {
	safeName, safeInput := redact.Redact(c.Name), redact.JSON(string(c.Input))
	te := ToolFinishedPayload{ID: c.ID, Name: safeName, Status: ToolPending}
	t, ok := s.cfg.Tools.Get(c.Name)
	auditCtx := context.WithoutCancel(ctx)
	summary := ""
	if ok && s.cfg.AuditLogger != nil {
		summary = audit.SummarizeAction(c.Name, string(c.Input))
	}
	logAudit := func(rec audit.Record, output string) string {
		rec.SessionID, rec.Tool, rec.ToolCallID, rec.ActionSummary = s.id, c.Name, c.ID, summary
		return s.writeToolAudit(auditCtx, rec, output)
	}
	var auditBlocked bool
	var exitCode *int
	var fullOutput string
	preflight := func(rec audit.Record) string {
		if msg := logAudit(rec, ""); msg != "" {
			auditBlocked = true
			return "tool blocked before execution because audit logging failed: " + msg
		}
		return ""
	}
	result := func(status ToolStatus, out string, errMsg string, start time.Time) (llm.Message, ToolFinishedPayload) {
		te.Status, te.Result, te.Error = status, redact.Redact(out), redact.Redact(errMsg)
		var duration *int64
		if !start.IsZero() {
			te.DurationMs = time.Since(start).Milliseconds()
			duration = &te.DurationMs
		}
		if !auditBlocked {
			if fullOutput == "" {
				fullOutput = out
			}
			rec := audit.Record{Event: "tool_result", Status: string(status), ExitCode: exitCode, DurationMs: duration}
			if msg := logAudit(rec, fullOutput); msg != "" {
				if !start.IsZero() {
					te.Status = ToolError
					msg = "tool ran but audit logging did not complete. Side effects may already have occurred: " + msg
				} else {
					msg = out + ". The audit result could not be recorded: " + msg
				}
				te.Result, te.Error = redact.Redact(msg), redact.Redact(msg)
			}
		}
		s.emit(Event{Type: EventToolFinished, ToolDone: &te})
		return llm.Message{Role: llm.RoleTool, ToolCallID: c.ID, Text: te.Result, IsError: te.Status != ToolOK}, te
	}

	s.emit(Event{Type: EventToolStarted, ToolStart: &ToolStartedPayload{ID: c.ID, Name: safeName, Input: safeInput}})
	if msg := preflight(audit.Record{Event: "tool_requested"}); msg != "" {
		return result(ToolDenied, msg, msg, time.Time{})
	}
	recordDecision := func(decision, source string) string {
		return preflight(audit.Record{Event: "decision", Decision: decision, DecisionSource: source})
	}
	if !ok {
		return result(ToolError, fmt.Sprintf("unknown tool %q", c.Name), fmt.Sprintf("unknown tool %q", c.Name), time.Time{})
	}

	if ctx.Err() != nil {
		return result(ToolCancelled, "cancelled by user", "cancelled by user", time.Time{})
	}

	appReq := t.NeedsApproval(c.Input)
	visible := appReq
	visible.Description = redact.Redact(visible.Description)
	visible.Diff = redact.Redact(visible.Diff)
	visible.Path = redact.Redact(visible.Path)
	visible.Command = redact.Redact(visible.Command)
	visible.Cwd = redact.Redact(visible.Cwd)
	sensitive := safeInput != string(c.Input) || safeName != c.Name || visible != appReq
	if sensitive {
		appReq.IsProtected = true
	}
	var evalRes policy.EvalResult
	if s.cfg.PolicySet != nil {
		evalRes = policy.Evaluate(policy.EvalRequest{
			ToolName:    c.Name,
			Input:       string(c.Input),
			Path:        appReq.Path,
			Command:     appReq.Command,
			IsProtected: appReq.IsProtected,
			IsDangerous: appReq.IsDangerous,
			Mode:        s.Mode(),
			IsHeadless:  s.cfg.IsHeadless,
			AutoApprove: s.cfg.AutoApprove,
		}, s.cfg.PolicySet)
	} else {
		verdict := s.cfg.Policy.Check(c.Name, appReq)
		evalRes = policy.EvalResult{
			Verdict: verdict,
			Source:  "mode",
		}
	}

	if evalRes.Verdict == permission.Ask && s.isAlwaysAllowed(c.Name) && !evalRes.IsFloor && !sensitive {
		evalRes.Verdict = permission.Allow
		evalRes.Source = "session"
	}

	switch evalRes.Verdict {
	case permission.Deny:
		if msg := recordDecision("deny", evalRes.Source); msg != "" {
			return result(ToolDenied, msg, msg, time.Time{})
		}
		return result(ToolDenied, "denied by permission policy", "denied by permission policy", time.Time{})
	case permission.Ask:
		if evalRes.IsFloor {
			appReq.IsDangerous = true
		}
		visible.IsProtected, visible.IsDangerous = appReq.IsProtected, appReq.IsDangerous
		resp, err := s.awaitApproval(ctx, c.ID, safeName, safeInput, visible)
		if err != nil {
			return result(ToolCancelled, "cancelled by user", "cancelled by user", time.Time{})
		}
		if sensitive && (resp.decision == DecisionAllowSession || resp.decision == DecisionAlwaysAllow) {
			resp.decision = DecisionAllow
		}
		switch resp.decision {
		case DecisionDeny:
			if msg := recordDecision("deny", "user"); msg != "" {
				return result(ToolDenied, msg, msg, time.Time{})
			}
			return result(ToolDenied, "the user denied this action", "the user denied this action", time.Time{})
		case DecisionDenyWithFeedback:
			fb := redact.Redact(resp.feedback)
			if len(fb) > 500 {
				fb = fb[:500]
			}
			if msg := recordDecision("deny", "user-feedback"); msg != "" {
				return result(ToolDenied, msg, msg, time.Time{})
			}
			msg := "the user denied this action: " + fb
			return result(ToolDenied, msg, msg, time.Time{})
		case DecisionAllowSession:
			if msg := recordDecision("allow", "session"); msg != "" {
				return result(ToolDenied, msg, msg, time.Time{})
			}
			s.mu.Lock()
			s.always[c.Name] = true
			s.mu.Unlock()
		case DecisionAlwaysAllow:
			if msg := recordDecision("allow", "user-saved"); msg != "" {
				return result(ToolDenied, msg, msg, time.Time{})
			}
			if s.cfg.PolicySet != nil {
				ruleStr := generateNarrowRule(c.Name, string(c.Input), appReq)
				_ = s.cfg.PolicySet.AddRule(policy.ScopeUser, policy.ActionAllow, ruleStr)
			}
		default: // DecisionAllow
			if msg := recordDecision("allow", "user"); msg != "" {
				return result(ToolDenied, msg, msg, time.Time{})
			}
		}
	case permission.Allow:
		if msg := recordDecision("allow", evalRes.Source); msg != "" {
			return result(ToolDenied, msg, msg, time.Time{})
		}
	}

	if isMutatingTool(c.Name) {
		s.mutatingMu.Lock()
		defer s.mutatingMu.Unlock()

		if s.cfg.Checkpointer != nil {
			s.mu.Lock()
			needCheckpoint := !s.checkpointTakenInTurn
			s.mu.Unlock()

			if needCheckpoint {
				info, err := s.cfg.Checkpointer.Create(ctx, fmt.Sprintf("Before %s in turn", c.Name))
				if ctx.Err() != nil {
					return result(ToolCancelled, "cancelled by user", "cancelled by user", time.Time{})
				}
				if err != nil {
					msg := "tool blocked because checkpoint creation failed: " + err.Error()
					return result(ToolError, msg, msg, time.Time{})
				}
				s.mu.Lock()
				s.checkpointTakenInTurn = true
				s.mu.Unlock()
				files := make([]string, len(info.SkippedFiles))
				for i, path := range info.SkippedFiles {
					files[i] = redact.Redact(path)
				}
				s.emit(Event{Type: EventCheckpointCreated, Checkpt: &CheckpointCreatedPayload{ID: info.ID, Files: files}})
			}
		}
	}

	if ctx.Err() != nil {
		return result(ToolCancelled, "cancelled by user", "cancelled by user", time.Time{})
	}
	start := time.Now()
	streamer := redact.NewStream(func(chunk string) {
		s.emit(Event{
			Type: EventToolOutputDelta,
			ToolOut: &ToolOutputDeltaPayload{
				ID:    c.ID,
				Chunk: chunk,
			},
		})
	})
	streamCtx := tools.ContextWithStream(ctx, streamer.Write)
	res, err := t.Run(streamCtx, json.RawMessage(c.Input))
	streamer.Flush()
	fullOutput = redact.Redact(res.Output)
	if ctx.Err() != nil {
		return result(ToolCancelled, "cancelled by user", "cancelled by user", start)
	}
	if err != nil {
		return result(ToolError, err.Error(), err.Error(), start)
	}
	out := truncate(fullOutput, maxToolOutput)
	if res.IsError {
		ec := 1
		exitCode = &ec
	} else {
		ec := 0
		exitCode = &ec
	}

	if res.IsError {
		return result(ToolError, out, out, start)
	}
	return result(ToolOK, out, "", start)
}

func generateNarrowRule(toolName, input string, req tools.ApprovalRequest) string {
	switch toolName {
	case "bash":
		if req.Command != "" {
			return fmt.Sprintf("bash(%s)", req.Command)
		}
		var args struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal([]byte(input), &args)
		return fmt.Sprintf("bash(%s)", args.Command)
	case "edit_file", "write_file":
		p := req.Path
		if p == "" {
			var args struct {
				Path string `json:"path"`
			}
			_ = json.Unmarshal([]byte(input), &args)
			p = args.Path
		}
		return fmt.Sprintf("edit(%s)", p)
	case "read_file":
		p := req.Path
		if p == "" {
			var args struct {
				Path string `json:"path"`
			}
			_ = json.Unmarshal([]byte(input), &args)
			p = args.Path
		}
		return fmt.Sprintf("read(%s)", p)
	default:
		return fmt.Sprintf("%s(*)", toolName)
	}
}

func isMutatingTool(name string) bool {
	return name == "bash" || name == "edit_file" || name == "write_file"
}

func (s *local) writeToolAudit(ctx context.Context, rec audit.Record, output string) string {
	if s.cfg.AuditLogger == nil {
		return ""
	}
	err := s.cfg.AuditLogger.LogRecord(ctx, rec, output)
	if err != nil && errors.Is(err, audit.ErrRequired) {
		return err.Error()
	}
	if w := s.cfg.AuditLogger.Warning(); w != "" {
		s.mu.Lock()
		already := s.auditWarned
		s.auditWarned = true
		s.mu.Unlock()
		if !already {
			s.emit(Event{Type: EventNotice, Notice: w})
		}
	}
	return ""
}

func (s *local) isAlwaysAllowed(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.always[name]
}

func (s *local) awaitApproval(ctx context.Context, id, name, input string, req tools.ApprovalRequest) (approvalResponse, error) {
	ch := make(chan approvalResponse, 1)
	s.mu.Lock()
	s.pending[id] = ch
	s.mu.Unlock()

	s.emit(Event{
		Type: EventApprovalRequested,
		Approval: &ApprovalRequestedPayload{
			ID:             id,
			Tool:           name,
			Input:          input,
			Description:    req.Description,
			Diff:           req.Diff,
			Path:           req.Path,
			Command:        req.Command,
			Cwd:            req.Cwd,
			TimeoutSeconds: req.TimeoutSeconds,
			IsDangerous:    req.IsDangerous,
			IsProtected:    req.IsProtected,
		},
	})

	select {
	case d := <-ch:
		return d, nil
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return approvalResponse{decision: DecisionDeny}, ctx.Err()
	case <-s.closed:
		return approvalResponse{decision: DecisionDeny}, ErrClosed
	}
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return strings.ToValidUTF8(s[:max], "") + fmt.Sprintf("\n... [truncated %d bytes]", len(s)-max)
}
