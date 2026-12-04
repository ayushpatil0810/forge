package agent

type EventType string

const (
	EventTokenDelta           EventType = "TokenDelta"
	EventThinkingDelta        EventType = "ThinkingDelta"
	EventToolStarted          EventType = "ToolStarted"
	EventToolOutputDelta      EventType = "ToolOutputDelta"
	EventToolFinished         EventType = "ToolFinished"
	EventApprovalRequested    EventType = "ApprovalRequested"
	EventCheckpointCreated    EventType = "CheckpointCreated"
	EventUsageUpdated         EventType = "UsageUpdated"
	EventRetryScheduled       EventType = "RetryScheduled"
	EventError                EventType = "Error"
	EventNotice               EventType = "Notice"
	EventCompactionStarted    EventType = "CompactionStarted"
	EventCompactionFinished   EventType = "CompactionFinished"
	EventManualCompactionDone EventType = "ManualCompactionDone"
	EventContextUsageUpdated  EventType = "ContextUsageUpdated"
	EventDone                 EventType = "Done"
)

type ToolStatus string

const (
	ToolPending   ToolStatus = "pending"
	ToolRunning   ToolStatus = "running"
	ToolOK        ToolStatus = "ok"
	ToolError     ToolStatus = "error"
	ToolDenied    ToolStatus = "denied"
	ToolCancelled ToolStatus = "cancelled"
)

// Typed payloads for events defined in SPEC §6.4.
// All fields are JSON-serializable so Wails can generate clean TypeScript types.

type TokenDeltaPayload struct {
	Text string `json:"text"`
}

type ThinkingDeltaPayload struct {
	Thinking string `json:"thinking"`
}

type ToolStartedPayload struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Input string `json:"input"`
}

type ToolOutputDeltaPayload struct {
	ID    string `json:"id"`
	Chunk string `json:"chunk"`
}

type ToolFinishedPayload struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Result     string     `json:"result"`
	DurationMs int64      `json:"durationMs"`
	Error      string     `json:"error,omitempty"`
	Status     ToolStatus `json:"status"`
}

type ApprovalRequestedPayload struct {
	ID             string `json:"id"` // equals the tool call ID
	Tool           string `json:"tool"`
	Input          string `json:"input"`
	Description    string `json:"description,omitempty"`
	Diff           string `json:"diff,omitempty"`
	Path           string `json:"path,omitempty"`
	Command        string `json:"command,omitempty"`
	Cwd            string `json:"cwd,omitempty"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
	IsDangerous    bool   `json:"is_dangerous,omitempty"`
	IsProtected    bool   `json:"is_protected,omitempty"`
}

type CheckpointCreatedPayload struct {
	ID    string   `json:"id"`
	Files []string `json:"files"`
}

type UsageUpdatedPayload struct {
	InputTokens         int     `json:"inputTokens"`
	OutputTokens        int     `json:"outputTokens"`
	Cost                float64 `json:"cost"`
	UnpricedCalls       int     `json:"unpricedCalls,omitempty"`
	CompactionTokens    int     `json:"compactionTokens,omitempty"`
	CompactionCost      float64 `json:"compactionCost,omitempty"`
	UnpricedCompactions int     `json:"unpricedCompactions,omitempty"`
}

func (u UsageUpdatedPayload) Delta(previous UsageUpdatedPayload) UsageUpdatedPayload {
	u.InputTokens -= previous.InputTokens
	u.OutputTokens -= previous.OutputTokens
	u.Cost -= previous.Cost
	u.UnpricedCalls -= previous.UnpricedCalls
	u.CompactionTokens -= previous.CompactionTokens
	u.CompactionCost -= previous.CompactionCost
	u.UnpricedCompactions -= previous.UnpricedCompactions
	return u
}

type ErrorPayload struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Guidance  string `json:"guidance,omitempty"`
	Retryable bool   `json:"retryable"`
}

type RetryScheduledPayload struct {
	Attempt     int    `json:"attempt"`
	MaxAttempts int    `json:"maxAttempts"`
	DelayMs     int64  `json:"delayMs"`
	Error       string `json:"error,omitempty"`
}

type DonePayload struct {
	Reason string `json:"reason"`
}

type CompactionStartedPayload struct {
	Tier   int    `json:"tier"`
	Reason string `json:"reason"`
}

type CompactionFinishedPayload struct {
	Tier         int    `json:"tier"`
	TokensBefore int    `json:"tokens_before"`
	TokensAfter  int    `json:"tokens_after"`
	SummaryChars int    `json:"summary_chars"`
	OK           bool   `json:"ok"`
	Error        string `json:"error,omitempty"`
}

type ContextUsagePayload struct {
	Used    int  `json:"used"`
	Window  int  `json:"window"`
	Percent int  `json:"percent"`
	Known   bool `json:"known"`
}

// Event is the single, flat, JSON-friendly envelope frontends consume (SPEC §6.4).
type Event struct {
	Seq             int64                      `json:"seq"`
	Type            EventType                  `json:"type"`
	Token           *TokenDeltaPayload         `json:"token,omitempty"`
	Thinking        *ThinkingDeltaPayload      `json:"thinking,omitempty"`
	ToolStart       *ToolStartedPayload        `json:"toolStart,omitempty"`
	ToolOut         *ToolOutputDeltaPayload    `json:"toolOut,omitempty"`
	ToolDone        *ToolFinishedPayload       `json:"toolDone,omitempty"`
	Approval        *ApprovalRequestedPayload  `json:"approval,omitempty"`
	Checkpt         *CheckpointCreatedPayload  `json:"checkpt,omitempty"`
	Usage           *UsageUpdatedPayload       `json:"usage,omitempty"`
	ContextUsage    *ContextUsagePayload       `json:"contextUsage,omitempty"`
	CompactionStart *CompactionStartedPayload  `json:"compactionStart,omitempty"`
	CompactionDone  *CompactionFinishedPayload `json:"compactionDone,omitempty"`
	Retry           *RetryScheduledPayload     `json:"retry,omitempty"`
	Err             *ErrorPayload              `json:"err,omitempty"`
	Notice          string                     `json:"notice,omitempty"`
	Done            *DonePayload               `json:"done,omitempty"`
}

func (e Event) Terminal() bool {
	return e.Type == EventDone || e.Type == EventError
}
