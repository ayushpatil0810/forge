package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/ayushpatil0810/forge/internal/agent"
	"github.com/ayushpatil0810/forge/internal/config"
	"github.com/ayushpatil0810/forge/internal/llm"
	"github.com/ayushpatil0810/forge/internal/permission"
	"github.com/ayushpatil0810/forge/internal/redact"
	"github.com/ayushpatil0810/forge/internal/session"
	"github.com/ayushpatil0810/forge/internal/tools"
)

// StripANSI removes ANSI escape sequences from a string.
func StripANSI(s string) string {
	return ansi.Strip(s)
}

func agentText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, agent.RedactSecrets(StripANSI(s)))
}

func isDumbTerminal() bool {
	return os.Getenv("TERM") == "dumb" || os.Getenv("NO_COLOR") != ""
}

func (m *Model) recallPrompt(previous bool) {
	if len(m.promptHistory) == 0 {
		return
	}
	if previous && m.historyIndex == len(m.promptHistory) {
		m.historyDraft = m.textarea.Value()
	}
	if previous {
		m.historyIndex = max(0, m.historyIndex-1)
	} else {
		m.historyIndex = min(len(m.promptHistory), m.historyIndex+1)
	}
	value := m.historyDraft
	if m.historyIndex < len(m.promptHistory) {
		value = m.promptHistory[m.historyIndex]
	}
	m.textarea.SetValue(value)
	m.textarea.CursorEnd()
	m.literalInput = true
}

func truncateVisual(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	return ansi.Truncate(s, maxWidth, strings.Repeat(".", min(3, maxWidth-1)))
}

type sessionClosedMsg struct{}
type renderTickMsg struct{}
type resetCtrlCMsg struct{}

type messageItem interface {
	render(width int, expanded bool, styles Styles) string
}

func transcriptHeading(label string, width int, heading, rule lipgloss.Style) string {
	label = truncateVisual(label, width)
	remaining := width - lipgloss.Width(label) - 1
	if remaining < 3 {
		return heading.Render(label)
	}
	line := "─"
	if isDumbTerminal() {
		line = "-"
	}
	return heading.Render(label) + " " + rule.Render(strings.Repeat(line, remaining))
}

type userMessage struct {
	text string
}

func (u userMessage) render(width int, _ bool, styles Styles) string {
	return transcriptHeading("You", width, styles.UserPrompt, styles.StatusBar) + "\n" + styles.AssistantText.Render(agentText(u.text))
}

type resumedMessage struct{ id string }

func (r resumedMessage) render(width int, _ bool, styles Styles) string {
	note := agentText(r.id) + ". New messages follow. Workspace files may have changed."
	return transcriptHeading("Resumed session", width, styles.ActivityLabel, styles.StatusBar) + "\n" +
		styles.SystemInfo.Render(ansi.Wrap(note, width, ""))
}

type assistantMessage struct {
	rendered string
}

func (a assistantMessage) render(_ int, _ bool, styles Styles) string {
	return styles.ActivityLabel.Render("Forge") + "\n" + a.rendered
}

type toolMessage struct {
	card *ToolCard
}

func (t toolMessage) render(width int, expanded bool, styles Styles) string {
	return t.card.Render(width, expanded, styles)
}

type errorMessage struct {
	text string
}

func (e errorMessage) render(_ int, _ bool, styles Styles) string {
	return styles.ErrorText.Render(agentText(e.text))
}

type systemMessage struct {
	text string
}

type checkpointMessage struct{ text string }

func (c checkpointMessage) render(_ int, _ bool, styles Styles) string {
	return styles.Checkpoint.Render(agentText(c.text))
}

func (s systemMessage) render(_ int, _ bool, styles Styles) string {
	return styles.SystemInfo.Render(agentText(s.text))
}

type errorCard struct {
	code     string
	message  string
	guidance string
}

func (e errorCard) render(width int, _ bool, styles Styles) string {
	boxWidth := max(1, width-2)
	icon := "✕"
	if isDumbTerminal() {
		icon = "[X]"
	}
	title := styles.ToolCardError.Bold(true).Render(fmt.Sprintf("%s ERROR [%s]", icon, agentText(e.code)))
	msg := styles.ErrorText.Render(agentText(e.message))
	content := title + "\n" + msg
	if e.guidance != "" {
		content += "\n\n" + styles.SystemInfo.Render("[i] How to fix: "+agentText(e.guidance))
	}
	return styles.ToolCardError.Width(boxWidth).Padding(0, 1).Render(content)
}

// Model is the Bubble Tea TUI state.
type Model struct {
	session  agent.Session
	styles   Styles
	renderer *MarkdownRenderer

	viewport viewport.Model
	textarea textarea.Model

	width  int
	height int
	ready  bool

	items             []messageItem
	toolCards         map[string]*ToolCard
	toolsExpanded     bool
	currentResponse   string
	activityLabel     string
	isStreaming       bool
	turnPending       bool
	stopping          bool
	compactCancel     context.CancelFunc
	compactionMode    permission.Mode
	checkpointPending bool
	manualCompaction  bool
	renderPending     bool
	usage             agent.Usage
	runCost           float64
	runTokens         int
	runCostUnknown    bool
	price             llm.PriceInfo
	providerName      string
	modelName         string
	baseURL           string
	version           string
	branch            string
	workspaceRoot     string
	store             *session.Store
	noSession         bool

	auditWarning          string
	pendingApproval       *agent.ApprovalRequestedPayload
	showApprovalDiff      bool
	previewingAlwaysAllow string
	enteringFeedback      bool
	feedbackText          string
	ctrlCPressed          bool
	wizard                *WizardState
	setupRequired         bool
	sessionPicker         *SessionPicker
	modelPicker           *modelPicker
	palette               *commandPalette
	confirmRestore        *restoreConfirmation
	literalInput          bool
	promptHistory         []string
	historyIndex          int
	historyDraft          string
	slashCursor           int
	slashDismissed        bool
	securityNotices       []string
	contextUsage          agent.ContextUsage
	contextWindowOverride int
	maxCostBudget         float64
	maxTokensBudget       int
	pendingModelSwitch    string
}

func formatTokenCount(n int) string {
	if n >= 1000000 {
		return fmt.Sprintf("%.1fM", float64(n)/1000000.0)
	}
	if n >= 1000 {
		return fmt.Sprintf("%dk", n/1000)
	}
	return fmt.Sprintf("%d", n)
}

// New creates a new TUI model bound to a Session.
func New(s agent.Session, theme Theme) Model {
	ta := textarea.New()
	ta.Placeholder = "Ask Forge or type / for commands"
	if isDumbTerminal() {
		ta.Prompt = "> "
	} else {
		ta.Prompt = "❯ "
	}
	ta.CharLimit = 0
	ta.MaxHeight = 0
	ta.ShowLineNumbers = false
	styles := NewStyles(theme)
	ta.FocusedStyle = textarea.Style{
		Base: styles.AssistantText, Text: styles.AssistantText, Prompt: styles.UserPrompt,
		Placeholder: styles.HelpText, CursorLine: styles.AssistantText, EndOfBuffer: styles.HelpText,
	}
	ta.BlurredStyle = ta.FocusedStyle
	ta.BlurredStyle.Prompt = styles.HelpText
	ta.Cursor.Style = styles.AssistantText
	ta.Focus()
	ta.SetWidth(80)
	ta.SetHeight(3)

	var cu agent.ContextUsage
	if s != nil {
		cu = s.ContextUsage()
	}

	m := Model{
		session:       s,
		contextUsage:  cu,
		styles:        styles,
		renderer:      newThemedMarkdownRenderer(theme),
		textarea:      ta,
		activityLabel: "Ready",
		toolCards:     make(map[string]*ToolCard),
	}
	return m
}

func (m *Model) SetBudget(maxCost float64, maxTokens int) {
	m.maxCostBudget = maxCost
	m.maxTokensBudget = maxTokens
}

func (m *Model) SetProviderInfo(provider, model string) {
	m.providerName = provider
	m.modelName = model
}

func (m *Model) SetPriceInfo(price llm.PriceInfo) {
	m.price = price
}

func (m *Model) SetBaseURL(url string) {
	m.baseURL = url
}

func (m *Model) SetContextWindowOverride(window int) {
	m.contextWindowOverride = window
}

func (m *Model) SetWizard(w *WizardState) {
	w.initialProvider, w.BaseURLInput = m.providerName, m.baseURL
	w.ModelInput = m.modelName
	for i, provider := range w.Providers {
		if strings.EqualFold(provider, m.providerName) {
			w.ProviderIndex = i
		}
	}
	m.wizard = w
}

// SetSetupRequired keeps the chat closed until a model has been chosen.
func (m *Model) SetSetupRequired(required bool) {
	m.setupRequired = required
}

func (m *Model) applyWizardSelection() error {
	provider, model := m.wizard.CurrentProvider(), m.wizard.SelectedModel()
	edits := config.UserModelEntry{ContextWindow: m.wizard.ContextWindow(), PriceIn: m.wizard.PriceIn(), PriceOut: m.wizard.PriceOut()}
	return m.saveModel(provider, model, strings.TrimSpace(m.wizard.BaseURLInput), &edits)
}

func (m *Model) modelMetadata(provider, model string, edits *config.UserModelEntry) (int, llm.PriceInfo, error) {
	cfg, err := config.Load(config.LoadOptions{WorkspaceRoot: m.workspaceRoot})
	if err != nil {
		return 0, llm.PriceInfo{}, err
	}
	entry := cfg.UserModel(provider, model)
	if edits != nil {
		entry = *edits
	}
	window := llm.ResolveContextInfo(provider, model, m.contextWindowOverride, entry.ContextWindow, 0).Window
	return window, llm.ResolvePriceInfo(provider, model, entry.PriceIn, entry.PriceOut), nil
}

func (m *Model) switchModel(provider, model string, window int, price llm.PriceInfo, force bool) error {
	baseURL := ""
	if strings.EqualFold(provider, m.providerName) {
		baseURL = m.baseURL
	}
	cfg, err := config.Load(config.LoadOptions{WorkspaceRoot: m.workspaceRoot})
	if err != nil {
		return err
	}
	if entry := cfg.UserModel(provider, model); entry.BaseURL != nil {
		baseURL = *entry.BaseURL
	}
	return m.switchModelAt(provider, model, baseURL, window, price, force)
}

func (m *Model) switchModelAt(provider, model, baseURL string, window int, price llm.PriceInfo, force bool) error {
	if err := validateModelEndpoint(effectiveEndpoint(provider, baseURL)); err != nil {
		return err
	}
	used := max(m.session.ContextUsage().Used, m.contextUsage.Used)
	if window > 0 && used > window {
		return fmt.Errorf("the conversation estimate (%d tokens) exceeds this model's window (%d). Run /compact or use /new", used, window)
	}
	destinationChanged := modelDestination(m.providerName, m.baseURL) != modelDestination(provider, baseURL)
	destinationNeedsConfirm := destinationChanged && !m.setupRequired && m.providerName != "" && m.providerName != "mock" && len(m.session.History()) > 0
	nearLimit := window > 0 && used > window*8/10 && !force
	selection := provider + "\x00" + model + "\x00" + baseURL
	if (destinationNeedsConfirm || nearLimit) && m.pendingModelSwitch != selection {
		m.pendingModelSwitch = selection
		if destinationNeedsConfirm {
			return fmt.Errorf("future requests send conversation and workspace context to %s. Select the same model again to confirm", modelDestination(provider, baseURL))
		}
		return fmt.Errorf("conversation estimate (%d tokens) exceeds 80%% of %s's window (%d). Run /compact or choose the model again to confirm", used, model, window)
	}
	p, err := openModel(provider, model, baseURL)
	if err != nil {
		return err
	}
	if err := m.session.SetProvider(p, window, price); err != nil {
		return err
	}
	m.SetProviderInfo(provider, model)
	m.SetPriceInfo(price)
	m.baseURL = baseURL
	m.contextUsage = m.session.ContextUsage()
	m.pendingModelSwitch = ""
	m.setupRequired = false
	if m.store != nil && !m.noSession {
		if err := m.store.UpdateSessionModel(context.Background(), m.session.ID(), provider, model); err != nil {
			m.items = append(m.items, errorMessage{text: "Active model changed, but its session metadata could not be saved: " + err.Error()})
			m.updateViewportContent()
		}
	}
	return nil
}

func (m *Model) saveModel(provider, model, baseURL string, edits *config.UserModelEntry) error {
	window, price, err := m.modelMetadata(provider, model, edits)
	if err != nil {
		return err
	}
	if err := m.switchModelAt(provider, model, baseURL, window, price, false); err != nil {
		return err
	}
	if edits == nil {
		err = config.SaveUserSelection(provider, model, baseURL)
	} else {
		err = config.SaveUserModel(provider, model, baseURL, edits.ContextWindow, edits.PriceIn, edits.PriceOut)
	}
	if err != nil {
		return fmt.Errorf("model changed for this session, but could not save the selection: %w", err)
	}
	return nil
}

func (m *Model) resumeSession(id string) error {
	if m.store == nil || m.noSession {
		return errors.New("session storage is unavailable")
	}
	data, err := session.LoadResumedSession(context.Background(), m.store, id)
	if err != nil {
		return err
	}
	if err := session.ValidateWorkspaceBinding(data.Session.Workspace, m.workspaceRoot, id); err != nil {
		return err
	}
	// shortcut: saved sessions identify provider kinds only, verify the endpoint when sessions record a profile.
	if m.setupRequired || !strings.EqualFold(data.Session.Provider, m.providerName) {
		return fmt.Errorf("select the session's provider %q before resuming", data.Session.Provider)
	}
	if data.Session.Model == "" {
		return errors.New("the saved session has no model")
	}
	cfg, err := config.Load(config.LoadOptions{WorkspaceRoot: m.workspaceRoot})
	if err != nil {
		return err
	}
	entry := cfg.UserModel(m.providerName, data.Session.Model)
	if entry.BaseURL != nil && modelDestination(m.providerName, *entry.BaseURL) != modelDestination(m.providerName, m.baseURL) {
		return fmt.Errorf("select the saved %s/%s endpoint in /models before resuming", m.providerName, data.Session.Model)
	}
	p, err := openModel(m.providerName, data.Session.Model, m.baseURL)
	if err != nil {
		return err
	}
	window, price, err := m.modelMetadata(m.providerName, data.Session.Model, nil)
	if err != nil {
		return err
	}
	state := agent.ResumeState{
		ID: id, History: data.History, Compactions: data.Compactions,
		Provider: p, ContextWindow: window, Price: price, Usage: data.TotalUsage,
	}
	if err := m.session.Resume(state); err != nil {
		return err
	}
	m.modelName = data.Session.Model
	m.SetPriceInfo(price)
	m.contextUsage = m.session.ContextUsage()
	m.pendingModelSwitch = ""
	m.currentResponse = ""
	m.activityLabel = "Ready"
	m.RestoreSession(data)
	return nil
}

func (m *Model) SetWorkspaceRoot(root string) {
	m.workspaceRoot = root
}

func (m *Model) SetSessionStore(s *session.Store, noSession bool) {
	m.store = s
	m.noSession = noSession
	if interactive, ok := m.session.(interface{ SetHistoryStore(agent.HistoryStore) }); ok {
		var history agent.HistoryStore
		if s != nil && !noSession {
			history = s
		}
		interactive.SetHistoryStore(history)
	}
}

func (m *Model) SetSessionPicker(p *SessionPicker) {
	m.sessionPicker = p
}

// SetSecurityNotices stores project-config warnings for a one-time notice
// on the first screen and in the footer (F-007).
func (m *Model) SetSecurityNotices(notices []string) {
	if len(notices) == 0 {
		m.securityNotices = nil
		return
	}
	m.securityNotices = append([]string(nil), notices...)
}

func (m *Model) RestoreSession(data *session.ResumedSessionData) {
	m.items = nil
	m.toolCards = make(map[string]*ToolCard)
	m.promptHistory = nil
	m.usage = data.TotalUsage

	for _, msg := range data.Messages {
		switch msg.Role {
		case "user":
			m.items = append(m.items, userMessage{text: agent.RedactSecrets(msg.Content)})
			m.promptHistory = append(m.promptHistory, agentText(msg.Content))
		case "assistant":
			if msg.Content != "" {
				rendered, _ := m.renderer.Render(agent.RedactSecrets(msg.Content))
				m.items = append(m.items, assistantMessage{rendered: rendered})
			}
			if tcs, ok := data.ToolCallsByMsg[msg.ID]; ok {
				for _, tc := range tcs {
					card := NewToolCard(tc.ID, agent.RedactSecrets(tc.Name), redact.JSON(tc.Input))
					card.Status = agent.ToolStatus(tc.Status)
					if card.Status == agent.ToolPending || card.Status == agent.ToolRunning || tc.Status == "interrupted" {
						card.Status = agent.ToolCancelled
					}
					card.DurationMs = tc.DurationMs
					card.Output = agent.RedactSecrets(tc.Output)
					m.items = append(m.items, toolMessage{card: card})
					m.toolCards[tc.ID] = card
				}
			}
		}
	}

	m.promptHistory = m.promptHistory[max(0, len(m.promptHistory)-50):]
	m.historyIndex, m.historyDraft = len(m.promptHistory), ""
	m.items = append(m.items, resumedMessage{id: data.Session.ID})
	m.updateViewportContent()
	m.viewport.GotoBottom()
}

func (m *Model) SetVersion(v string) {
	m.version = v
	m.updateViewportContent()
}

func (m *Model) SetGitBranch(b string) {
	m.branch = b
	m.updateViewportContent()
}

func (m *Model) cyclePermissionMode() {
	curr := m.session.Mode()
	var next permission.Mode
	switch curr {
	case permission.ModeDefault: // "ask"
		next = permission.ModeAcceptEdits
	case permission.ModeAcceptEdits:
		next = permission.ModePlan
	case permission.ModePlan:
		next = permission.ModeDefault
	default:
		next = permission.ModeDefault
	}
	m.session.SetMode(next)
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(
		textarea.Blink,
		waitForEvent(m.session.Events()),
	)
}

func waitForEvent(ch <-chan agent.Event) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return sessionClosedMsg{}
		}
		return ev
	}
}

func (m Model) displayMode() permission.Mode {
	mode := m.compactionMode
	if m.session != nil && m.compactCancel == nil {
		mode = m.session.Mode()
	}
	if mode == "" {
		return permission.ModeDefault
	}
	return mode
}

func (m *Model) respond(decision agent.Decision, feedback ...string) {
	if err := m.session.Respond(m.pendingApproval.ID, decision, feedback...); err != nil {
		m.items = append(m.items, errorMessage{text: "Could not send approval decision: " + err.Error()})
	}
	m.pendingApproval = nil
	m.enteringFeedback, m.previewingAlwaysAllow, m.feedbackText = false, "", ""
	m.activityLabel = "Processing tool decision..."
	m.textarea.Focus()
	m.updateViewportContent()
}

func (m *Model) finishCompaction(err error) {
	m.manualCompaction, m.isStreaming, m.stopping = false, false, false
	m.compactCancel = nil
	m.activityLabel = "Ready"
	if err != nil {
		m.activityLabel = "Error"
		if errors.Is(err, context.Canceled) {
			m.activityLabel = "Interrupted"
		} else {
			m.items = append(m.items, errorMessage{text: "Compaction failed: " + err.Error()})
		}
	}
	m.updateViewportContent()
}

func (m Model) busy() bool {
	return m.isStreaming || m.turnPending || m.checkpointPending
}

func (m *Model) stopTurn() {
	if m.stopping {
		return
	}
	m.stopping = true
	if m.compactCancel != nil {
		m.compactCancel()
	} else {
		m.session.Cancel()
	}
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyMsg); ok && m.confirmRestore != nil {
		if key.Paste {
			return m, nil
		}
		switch key.String() {
		case "esc", "ctrl+c", "n":
			m.confirmRestore = nil
		case "y":
			confirmation := m.confirmRestore
			m.confirmRestore = nil
			m.checkpointPending, m.activityLabel = true, "Restoring checkpoint..."
			return m, func() tea.Msg {
				if confirmation.preview == nil {
					return checkpointResultMsg{runCheckpointCommand(m.session, confirmation.input)}
				}
				chk := m.session.Checkpointer().(agent.CheckpointPreviewer)
				info, err := chk.RestorePreview(context.Background(), *confirmation.preview)
				return checkpointResultMsg{checkpointRestored(m.session, info, err)}
			}
		case "up":
			m.confirmRestore.offset = max(0, m.confirmRestore.offset-1)
		case "down":
			if m.confirmRestore.preview != nil {
				m.confirmRestore.offset = min(m.confirmRestore.offset+1, len(m.confirmRestore.preview.Files))
			}
		}
		return m, nil
	}
	if key, ok := msg.(tea.KeyMsg); ok && m.palette != nil {
		switch key.Type {
		case tea.KeyEsc, tea.KeyCtrlC, tea.KeyCtrlK:
			m.palette = nil
		case tea.KeyUp:
			m.palette.cursor = max(0, m.palette.cursor-1)
		case tea.KeyDown:
			m.palette.cursor = max(0, min(len(m.palette.matches())-1, m.palette.cursor+1))
		case tea.KeyEnter:
			choices := m.palette.matches()
			if len(choices) > 0 {
				command := choices[m.palette.cursor].command
				m.palette = nil
				if m.busy() {
					return m, nil
				}
				return m.runAction(command)
			}
		default:
			m.palette.query = editSearch(m.palette.query, key)
			m.palette.cursor = 0
		}
		return m, nil
	}
	if discovery, ok := msg.(modelDiscoveryMsg); ok {
		if m.wizard != nil && discovery.wizard == m.wizard && discovery.request == m.wizard.discoveryRequest {
			m.wizard.applyDiscovery(discovery)
		}
		return m, nil
	}
	if m.wizard != nil {
		switch msg := msg.(type) {
		case tea.WindowSizeMsg:
			m.width, m.height = msg.Width, msg.Height
		case tea.KeyMsg:
			done, cmd := m.wizard.Update(msg)
			if done {
				if m.wizard.Step == wizardStepDone {
					if err := m.applyWizardSelection(); err != nil {
						m.wizard.Step = wizardStepModel
						m.wizard.StatusMsg = agent.RedactSecrets(err.Error())
						return m, cmd
					}
				} else if m.setupRequired {
					m.items = append(m.items, systemMessage{text: "Setup skipped. Type /settings to configure a model, or /models to switch provider."})
				}
				picker := m.modelPicker
				m.modelPicker = nil
				if m.wizard.Step != wizardStepDone {
					m.modelPicker = picker
				}
				m.wizard.cancelDiscovery()
				m.wizard = nil
				m.textarea.Focus()
				m.updateViewportContent()
				return m, cmd
			}
			return m, cmd
		}
	}
	if m.modelPicker != nil {
		if key, ok := msg.(tea.KeyMsg); ok {
			m.updateModelPicker(key)
			return m, nil
		}
	}

	if m.sessionPicker != nil {
		switch msg := msg.(type) {
		case tea.KeyMsg:
			selectedID, done, cmd := m.sessionPicker.Update(msg)
			if done {
				if selectedID != "" {
					if err := m.resumeSession(selectedID); err != nil {
						m.sessionPicker.status = agentText("Could not resume: " + err.Error())
						return m, nil
					}
				}
				m.sessionPicker = nil
				m.textarea.Focus()
				m.updateViewportContent()
				return m, cmd
			}
			return m, cmd
		}
	}

	var (
		tiCmd tea.Cmd
		vpCmd tea.Cmd
		cmds  []tea.Cmd
	)

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		followTail := m.ready && m.viewport.AtBottom()
		m.width = msg.Width
		m.height = msg.Height
		m.renderer.SetWidth(max(1, msg.Width-4))

		inputHeight := min(3, max(1, msg.Height-2))
		viewportHeight := max(0, msg.Height-inputHeight-1)
		if msg.Height >= 20 {
			viewportHeight = msg.Height - 7
		}

		if !m.ready {
			m.viewport = viewport.New(msg.Width, viewportHeight)
			m.ready = true
		} else {
			m.viewport.Width = msg.Width
			m.viewport.Height = viewportHeight
		}

		m.textarea.SetWidth(msg.Width)
		m.textarea.SetHeight(inputHeight)
		m.updateViewportContent()
		if followTail && (len(m.items) > 0 || m.pendingApproval != nil || m.currentResponse != "") {
			m.viewport.GotoBottom()
		}

	case tea.KeyMsg:
		if m.pendingApproval != nil {
			if msg.Paste && !m.enteringFeedback {
				return m, nil
			}
			if m.enteringFeedback {
				if msg.Type == tea.KeyEnter {
					fb := m.feedbackText
					m.respond(agent.DecisionDenyWithFeedback, fb)
					return m, nil
				}
				if msg.Type == tea.KeyEsc || msg.Type == tea.KeyCtrlC {
					m.enteringFeedback = false
					m.feedbackText = ""
					m.updateViewportContent()
					return m, nil
				}
				if msg.Type == tea.KeyBackspace {
					if len(m.feedbackText) > 0 {
						runes := []rune(m.feedbackText)
						m.feedbackText = string(runes[:len(runes)-1])
						m.updateViewportContent()
					}
					return m, nil
				}
				if msg.Type == tea.KeyRunes {
					feedback := []rune(m.feedbackText + StripANSI(string(msg.Runes)))
					m.feedbackText = string(feedback[:min(500, len(feedback))])
					m.updateViewportContent()
					return m, nil
				}
				return m, nil
			}

			if m.previewingAlwaysAllow != "" {
				switch msg.String() {
				case "y", "Y":
					m.respond(agent.DecisionAlwaysAllow)
					return m, nil
				case "n", "N", "esc", "ctrl+c":
					m.previewingAlwaysAllow = ""
					m.updateViewportContent()
					return m, nil
				default:
					return m, nil
				}
			}

			switch msg.String() {
			case "y", "Y":
				m.respond(agent.DecisionAllow)
				return m, nil
			case "a":
				if !m.pendingApproval.IsDangerous && !m.pendingApproval.IsProtected {
					m.respond(agent.DecisionAllowSession)
					return m, nil
				}
				return m, nil
			case "A":
				if !m.pendingApproval.IsDangerous && !m.pendingApproval.IsProtected {
					rule := ""
					if m.pendingApproval.Command != "" {
						rule = fmt.Sprintf("bash(%s)", m.pendingApproval.Command)
					} else if m.pendingApproval.Path != "" {
						rule = fmt.Sprintf("edit(%s)", m.pendingApproval.Path)
					} else {
						rule = fmt.Sprintf("%s(*)", m.pendingApproval.Tool)
					}
					m.previewingAlwaysAllow = rule
					m.updateViewportContent()
					return m, nil
				}
				return m, nil
			case "n", "N", "d", "D":
				m.respond(agent.DecisionDeny)
				return m, nil
			case "f", "F":
				m.enteringFeedback = true
				m.feedbackText = ""
				m.updateViewportContent()
				return m, nil
			case "e", "E":
				m.showApprovalDiff = !m.showApprovalDiff
				m.updateViewportContent()
				return m, nil
			case "tab":
				// Tab switches permission mode from the prompt. It must not
				// do that while an approval card is open (F-023).
				return m, nil
			case "ctrl+c", "esc":
				m.respond(agent.DecisionDeny)
				return m, nil
			case "up", "down", "pgup", "pgdown":
				m.viewport, vpCmd = m.viewport.Update(msg)
				return m, vpCmd
			default:
				return m, nil
			}
		}

		if msg.Type == tea.KeyTab && !m.busy() && strings.TrimSpace(m.textarea.Value()) == "" {
			m.cyclePermissionMode()
			m.updateViewportContent()
			return m, nil
		}
		if choices := m.slashChoices(); len(choices) > 0 && !msg.Alt {
			switch msg.Type {
			case tea.KeyUp:
				m.slashCursor = max(0, m.slashCursor-1)
				return m, nil
			case tea.KeyDown:
				m.slashCursor = min(len(choices)-1, m.slashCursor+1)
				return m, nil
			case tea.KeyEsc:
				m.slashDismissed = true
				return m, nil
			case tea.KeyTab:
				m.textarea.SetValue(choices[min(m.slashCursor, len(choices)-1)].command)
				m.textarea.CursorEnd()
				m.slashCursor = 0
				return m, nil
			}
		}

		switch msg.Type {
		case tea.KeyCtrlK:
			if !m.busy() {
				m.palette = &commandPalette{}
			}
			return m, nil
		case tea.KeyCtrlJ:
			m.textarea.InsertString("\n")
			return m, nil
		case tea.KeyUp, tea.KeyDown:
			if msg.Alt {
				m.recallPrompt(msg.Type == tea.KeyUp)
				return m, nil
			}
		case tea.KeyPgUp, tea.KeyPgDown:
			m.viewport, vpCmd = m.viewport.Update(msg)
			return m, vpCmd
		case tea.KeyCtrlC:
			if m.checkpointPending {
				return m, nil
			}
			if m.isStreaming || m.turnPending {
				m.stopTurn()
				return m, nil
			}
			if m.ctrlCPressed {
				m.session.Cancel()
				return m, tea.Quit
			}
			m.ctrlCPressed = true
			cmds = append(cmds, tea.Tick(1500*time.Millisecond, func(time.Time) tea.Msg {
				return resetCtrlCMsg{}
			}))
			return m, tea.Batch(cmds...)

		case tea.KeyCtrlO:
			m.toolsExpanded = !m.toolsExpanded
			m.updateViewportContent()
			return m, nil

		case tea.KeyEsc:
			if m.isStreaming || m.turnPending {
				m.stopTurn()
				return m, nil
			}

		case tea.KeyEnter:
			if msg.Alt {
				m.textarea.InsertString("\n")
				return m, nil
			}

			input := strings.TrimSpace(m.textarea.Value())
			if input == "" || m.isStreaming || m.turnPending || m.checkpointPending {
				return m, nil
			}
			if choices := m.slashChoices(); len(choices) > 0 {
				input = choices[min(m.slashCursor, len(choices)-1)].command
			}
			m.slashCursor, m.slashDismissed = 0, false
			shownInput := agentText(input)

			if !m.literalInput && strings.HasPrefix(input, "/") && !strings.Contains(input, "\n") {
				m.textarea.Reset()
				return m.runAction(input)
			}

			if m.setupRequired {
				m.items = append(m.items, systemMessage{text: "Choose a model before sending a message."})
				m.SetWizard(NewWizardState())
				m.updateViewportContent()
				return m, nil
			}

			m.pendingModelSwitch = ""
			m.isStreaming = true
			if m.providerName == "ollama" || m.providerName == "lmstudio" {
				m.activityLabel = "Loading local model..."
			} else {
				m.activityLabel = "Thinking..."
			}
			m.currentResponse = ""
			m.updateViewportContent()

			if m.store != nil && !m.noSession {
				if err := m.store.UpdateSessionModel(context.Background(), m.session.ID(), m.providerName, m.modelName); err != nil {
					m.isStreaming = false
					m.activityLabel = "Error"
					m.items = append(m.items, errorMessage{text: "Could not save the active model for this session: " + err.Error()})
					m.updateViewportContent()
					return m, nil
				}
			}

			if err := m.session.Send(context.Background(), input); err != nil {
				m.isStreaming = false
				m.activityLabel = "Error"
				m.items = append(m.items, errorMessage{text: "Send error: " + err.Error()})
				m.updateViewportContent()
			} else {
				m.turnPending = true
				m.items = append(m.items, userMessage{text: shownInput})
				m.updateViewportContent()
				if m.store != nil && !m.noSession {
					if err := m.store.UpdateSessionTitle(context.Background(), m.session.ID(), input); err != nil {
						m.items = append(m.items, errorMessage{text: "Could not save the session title: " + err.Error()})
						m.updateViewportContent()
					}
				}
				m.textarea.Reset()
				m.literalInput = false
				m.promptHistory = append(m.promptHistory, shownInput)
				if len(m.promptHistory) > 50 {
					m.promptHistory = m.promptHistory[1:]
				}
				m.historyIndex = len(m.promptHistory)
				m.historyDraft = ""
			}
			return m, nil
		}

	case compactResultMsg:
		if m.manualCompaction {
			m.finishCompaction(msg.err)
		}

	case resetCtrlCMsg:
		m.ctrlCPressed = false

	case restorePreviewMsg:
		m.checkpointPending = false
		m.activityLabel = "Ready"
		if msg.err != nil {
			m.items = append(m.items, errorMessage{text: "Could not preview checkpoint: " + msg.err.Error()})
			m.updateViewportContent()
		} else {
			m.confirmRestore = &restoreConfirmation{input: msg.input, preview: &msg.preview}
		}

	case checkpointResultMsg:
		m.checkpointPending = false
		m.activityLabel = "Ready"
		m.items = append(m.items, msg.item)
		m.updateViewportContent()

	case reviewResultMsg:
		m.checkpointPending = false
		m.activityLabel = "Ready"
		m.items = append(m.items, systemMessage{text: msg.text})
		m.updateViewportContent()

	case renderTickMsg:
		m.renderPending = false
		m.updateViewportContent()

	case agent.Event:
		ev := msg
		switch ev.Type {
		case agent.EventTokenDelta:
			m.isStreaming = true
			if ev.Token != nil {
				m.currentResponse += ev.Token.Text
				if m.activityLabel == "Thinking..." || m.activityLabel == "Loading local model..." || m.activityLabel == "Ready" {
					m.activityLabel = "Writing..."
				}
				if !m.renderPending {
					m.renderPending = true
					cmds = append(cmds, tea.Tick(40*time.Millisecond, func(time.Time) tea.Msg {
						return renderTickMsg{}
					}))
				}
			}

		case agent.EventThinkingDelta:
			m.isStreaming = true
			m.activityLabel = "Thinking..."

		case agent.EventToolStarted:
			if ev.ToolStart != nil {
				m.isStreaming = true
				// If we had buffered assistant response text, commit it before tool card
				if m.currentResponse != "" {
					rendered, _ := m.renderer.Render(m.currentResponse)
					m.items = append(m.items, assistantMessage{rendered: rendered})
					m.currentResponse = ""
				}
				tc := NewToolCard(ev.ToolStart.ID, ev.ToolStart.Name, ev.ToolStart.Input)
				m.toolCards[tc.ID] = tc
				m.items = append(m.items, toolMessage{card: tc})
				m.activityLabel = fmt.Sprintf("Running %s...", tc.Name)
				m.updateViewportContent()
			}

		case agent.EventNotice:
			if ev.Notice != "" {
				if m.auditWarning == "" && strings.Contains(strings.ToLower(ev.Notice), "audit") {
					m.auditWarning = ev.Notice
				} else {
					m.items = append(m.items, systemMessage{text: ev.Notice})
				}
				m.updateViewportContent()
			}

		case agent.EventToolOutputDelta:
			if ev.ToolOut != nil {
				if tc, ok := m.toolCards[ev.ToolOut.ID]; ok {
					tc.Output += ev.ToolOut.Chunk
					if len(tc.Output) > tools.MaxBashOutputBytes {
						tc.Output = tools.TruncateHeadTail(tc.Output, tools.MaxBashOutputBytes, tools.HeadBashBytes, tools.TailBashBytes)
					}
					if (m.toolsExpanded || tc.Name == "bash") && !m.renderPending {
						m.renderPending = true
						cmds = append(cmds, tea.Tick(40*time.Millisecond, func(time.Time) tea.Msg { return renderTickMsg{} }))
					}
				}
			}

		case agent.EventToolFinished:
			if ev.ToolDone != nil {
				if tc, ok := m.toolCards[ev.ToolDone.ID]; ok {
					tc.Status = ev.ToolDone.Status
					tc.DurationMs = ev.ToolDone.DurationMs
					if ev.ToolDone.Result != "" {
						tc.Output = ev.ToolDone.Result
					}
					if ev.ToolDone.Error != "" {
						tc.Output = ev.ToolDone.Error
					}
					m.activityLabel = "Thinking..."
					m.updateViewportContent()
				}
			}

		case agent.EventApprovalRequested:
			if ev.Approval != nil && !m.stopping {
				m.pendingApproval = ev.Approval
				if tc := m.toolCards[ev.Approval.ID]; tc != nil {
					tc.Diff = ev.Approval.Diff
				}
				m.showApprovalDiff = false
				m.activityLabel = "Awaiting approval..."
				m.textarea.Blur()
				m.updateViewportContent()
				m.viewport.GotoBottom()
			}

		case agent.EventCheckpointCreated:
			if ev.Checkpt != nil && ev.Checkpt.ID != "" {
				text := "Checkpoint created [" + ev.Checkpt.ID + "]"
				if len(ev.Checkpt.Files) > 0 {
					text += "\n" + strings.Join(ev.Checkpt.Files, "\n")
				}
				m.items = append(m.items, checkpointMessage{text: text})
				m.updateViewportContent()
			}

		case agent.EventUsageUpdated:
			if ev.Usage != nil {
				delta := ev.Usage.Delta(m.usage)
				m.usage = *ev.Usage
				m.runCost += delta.Cost
				m.runTokens += delta.InputTokens + delta.OutputTokens
				m.runCostUnknown = m.runCostUnknown || delta.UnpricedCalls > 0
				if m.store != nil && !m.noSession {
					if err := m.store.SaveUsageDelta(context.Background(), m.session.ID(), m.modelName, delta); err != nil {
						m.items = append(m.items, errorMessage{text: "Could not save usage: " + err.Error()})
						m.updateViewportContent()
					}
				}
			}

		case agent.EventContextUsageUpdated:
			if ev.ContextUsage != nil {
				m.contextUsage = *ev.ContextUsage
			}

		case agent.EventCompactionStarted:
			if ev.CompactionStart != nil {
				m.activityLabel = fmt.Sprintf("Compacting context (tier %d)...", ev.CompactionStart.Tier)
				m.updateViewportContent()
			}

		case agent.EventManualCompactionDone:
			if !m.manualCompaction {
				break
			}
			if ev.Done != nil && ev.Done.Reason == "cancelled" {
				m.finishCompaction(context.Canceled)
			} else if ev.Err != nil {
				m.finishCompaction(errors.New(ev.Err.Message))
			} else {
				m.finishCompaction(nil)
			}

		case agent.EventCompactionFinished:
			if !m.manualCompaction && m.turnPending {
				m.activityLabel = "Thinking..."
			}
			if ev.CompactionDone != nil {
				if ev.CompactionDone.OK {
					line := fmt.Sprintf("Compacted context: %s → %s tokens",
						formatTokenCount(ev.CompactionDone.TokensBefore),
						formatTokenCount(ev.CompactionDone.TokensAfter),
					)
					m.items = append(m.items, systemMessage{text: line})
				} else if ev.CompactionDone.Error != "" && !m.manualCompaction {
					m.items = append(m.items, errorMessage{text: fmt.Sprintf("Compaction failed: %s", ev.CompactionDone.Error)})
				}
				m.updateViewportContent()
			}

		case agent.EventDone:
			m.isStreaming = false
			m.turnPending = false
			m.stopping = false
			m.enteringFeedback, m.previewingAlwaysAllow, m.feedbackText = false, "", ""
			m.pendingApproval = nil
			m.textarea.Focus()
			m.activityLabel = "Ready"
			if ev.Done != nil && ev.Done.Reason == "completed" {
				m.activityLabel = "Completed"
			}
			if ev.Done != nil && ev.Done.Reason == "cancelled" {
				m.activityLabel = "Interrupted"
			}
			if ev.Done != nil && ev.Done.Reason == "budget_exceeded" {
				m.activityLabel = "Budget exceeded"
				if m.runCostUnknown && m.maxCostBudget > 0 {
					m.items = append(m.items, errorMessage{text: "Cost budget stopped this run because the response cost could not be verified."})
				} else {
					m.items = append(m.items, errorMessage{text: "Budget exceeded. Use /budget <amount> to raise the budget for this run."})
				}
			}
			if m.currentResponse != "" {
				if ev.Done != nil && ev.Done.Reason == "cancelled" {
					m.currentResponse += "\n\n*[Interrupted]*"
				}
				rendered, _ := m.renderer.Render(m.currentResponse)
				m.items = append(m.items, assistantMessage{rendered: rendered})
				m.currentResponse = ""
			}
			m.updateViewportContent()

		case agent.EventRetryScheduled:
			if ev.Retry != nil {
				m.activityLabel = fmt.Sprintf("Retrying in %dms (attempt %d/%d)...", ev.Retry.DelayMs, ev.Retry.Attempt, ev.Retry.MaxAttempts)
				m.updateViewportContent()
			}

		case agent.EventError:
			m.isStreaming = false
			m.turnPending = false
			m.stopping = false
			m.enteringFeedback, m.previewingAlwaysAllow, m.feedbackText = false, "", ""
			m.pendingApproval = nil
			m.textarea.Focus()
			m.activityLabel = "Error"
			if m.currentResponse != "" {
				rendered, _ := m.renderer.Render(m.currentResponse)
				m.items = append(m.items, assistantMessage{rendered: rendered})
				m.currentResponse = ""
			}
			code := "error"
			errMsg := "unknown error"
			guidance := ""
			if ev.Err != nil {
				code = ev.Err.Code
				errMsg = ev.Err.Message
				guidance = ev.Err.Guidance
			}
			m.items = append(m.items, errorCard{code: code, message: errMsg, guidance: guidance})
			m.updateViewportContent()
		}
		// Continue listening for next session event
		cmds = append(cmds, waitForEvent(m.session.Events()))

	case sessionClosedMsg:
		// Channel closed
	}

	previousInput := m.textarea.Value()
	if key, ok := msg.(tea.KeyMsg); ok && key.Paste {
		m.textarea.InsertString(strings.ReplaceAll(StripANSI(string(key.Runes)), "\r\n", "\n"))
		m.literalInput = true
	} else {
		m.textarea, tiCmd = m.textarea.Update(msg)
	}
	if m.textarea.Value() == "" {
		m.literalInput = false
	}
	if m.textarea.Value() != previousInput {
		m.slashCursor, m.slashDismissed = 0, false
	}
	if _, editing := msg.(tea.KeyMsg); !editing {
		m.viewport, vpCmd = m.viewport.Update(msg)
	}
	cmds = append(cmds, tiCmd, vpCmd)

	return m, tea.Batch(cmds...)
}

type checkpointResultMsg struct{ item messageItem }

func (m Model) startCheckpoint(input string) (Model, tea.Cmd) {
	m.checkpointPending = true
	m.activityLabel = "Working with checkpoints..."
	m.updateViewportContent()
	return m, checkpointCommand(m.session, input)
}

func checkpointCommand(s agent.Session, input string) tea.Cmd {
	return func() tea.Msg { return checkpointResultMsg{runCheckpointCommand(s, input)} }
}

func runCheckpointCommand(s agent.Session, input string) messageItem {
	ctx := context.Background()
	chk := s.Checkpointer()
	if chk == nil {
		return systemMessage{text: "Checkpoints are not enabled for this session."}
	}
	if input == "/checkpoints" {
		list, err := chk.List(ctx, 10)
		if err != nil {
			return errorMessage{text: fmt.Sprintf("failed to list checkpoints: %v", err)}
		}
		if len(list) == 0 {
			return systemMessage{text: "No checkpoints recorded yet. Snapshots are created automatically before file edits."}
		}
		var sb strings.Builder
		sb.WriteString("Checkpoints (newest first):\n")
		for _, cp := range list {
			fmt.Fprintf(&sb, "• [%s] %s (%s)\n", cp.ID, cp.Message, cp.Timestamp.Format("Jan 02 15:04"))
		}
		sb.WriteString("\nUse /restore <id> or /undo to revert files.")
		return checkpointMessage{text: sb.String()}
	}

	var target agent.CheckpointInfo
	if input == "/undo" {
		list, err := chk.List(ctx, 2)
		if err != nil {
			return errorMessage{text: fmt.Sprintf("failed to list checkpoints: %v", err)}
		}
		if len(list) == 0 {
			return errorMessage{text: "No checkpoints available to undo."}
		}
		target = list[len(list)-1]
	} else {
		parts := strings.Fields(input)
		if len(parts) != 2 {
			return errorMessage{text: "Usage: /restore <checkpoint_id>"}
		}
		target.ID = parts[1]
	}
	info, err := chk.Restore(ctx, target.ID)
	if err != nil {
		return errorMessage{text: fmt.Sprintf("restore failed: %v", err)}
	}
	return checkpointRestored(s, info, nil)
}

func checkpointRestored(s agent.Session, info agent.CheckpointInfo, err error) messageItem {
	if err != nil {
		return errorMessage{text: "Restore failed: " + err.Error()}
	}
	if err := s.UncompactAfter(info.Timestamp); err != nil {
		return errorMessage{text: fmt.Sprintf("Restored workspace to checkpoint %s, but could not restore context compaction state: %v", info.ID, err)}
	}
	return checkpointMessage{text: fmt.Sprintf("Restored workspace to checkpoint %s", info.ID)}
}

func renderSecurityNotices(notices []string, styles Styles) string {
	if len(notices) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Security notice: project configuration ignored the following (SEC-6):\n")
	for _, n := range notices {
		b.WriteString("! ")
		b.WriteString(agent.RedactSecrets(n))
		b.WriteString("\n")
	}
	return styles.ToolCardError.Render(strings.TrimRight(b.String(), "\n"))
}

func (m *Model) updateViewportContent() {
	renderWidth := m.width
	if renderWidth <= 0 {
		renderWidth = 80
	}

	if len(m.items) == 0 && m.currentResponse == "" && m.pendingApproval == nil {
		banner := renderWelcomeBanner(renderWidth, m.viewport.Height, m.version, m.workspaceRoot, m.setupRequired, m.styles)
		if notice := renderSecurityNotices(m.securityNotices, m.styles); notice != "" {
			banner += "\n\n" + notice
		}
		m.viewport.SetContent(banner)
		return
	}

	var fullText strings.Builder
	for i, item := range m.items {
		if i > 0 {
			fullText.WriteString("\n\n")
		}
		fullText.WriteString(ansi.Hardwrap(item.render(renderWidth, m.toolsExpanded, m.styles), renderWidth, false))
	}

	if m.currentResponse != "" {
		if fullText.Len() > 0 {
			fullText.WriteString("\n\n")
		}
		rendered := agentText(m.currentResponse)
		fullText.WriteString(ansi.Hardwrap((assistantMessage{rendered: rendered}).render(renderWidth, false, m.styles), renderWidth, false))
	}

	if m.pendingApproval != nil {
		if fullText.Len() > 0 {
			fullText.WriteString("\n\n")
		}
		var card string
		if m.enteringFeedback {
			card = RenderFeedbackCard(m.feedbackText, renderWidth, m.styles)
		} else if m.previewingAlwaysAllow != "" {
			card = RenderAlwaysAllowPreviewCard(m.previewingAlwaysAllow, renderWidth, m.styles)
		} else {
			modeStr := string(m.displayMode())
			card = RenderApprovalCard(m.pendingApproval, modeStr, m.showApprovalDiff, renderWidth, m.styles)
		}
		fullText.WriteString(card)
	}

	wasBottom := m.viewport.AtBottom()
	m.viewport.SetContent(fullText.String())
	if wasBottom {
		m.viewport.GotoBottom()
	}
}

func (m Model) View() string {
	width := max(1, m.width)
	yolo := ""
	if m.session != nil && m.displayMode() == permission.ModeYOLO {
		label := "YOLO"
		if width >= 34 {
			label = "[! YOLO: AUTO-APPROVE ENABLED]"
		} else if width >= 8 {
			label = "[! YOLO]"
		}
		yolo = m.styles.ErrorText.Render(truncateVisual(label, width))
	}
	modalHeight := m.height
	if yolo != "" {
		modalHeight--
	}
	var modal string
	if m.confirmRestore != nil {
		modal = m.confirmRestore.render(width, modalHeight, m.styles)
	} else if m.palette != nil {
		modal = m.palette.render(width, modalHeight, m.styles)
	} else if m.wizard != nil {
		modal = m.wizard.Render(width, m.styles)
	} else if m.modelPicker != nil {
		modal = m.modelPicker.render(width, modalHeight, m.styles)
	} else if m.sessionPicker != nil {
		modal = m.sessionPicker.render(width, modalHeight, m.styles)
	}
	if modal != "" {
		if modalHeight <= 0 {
			return yolo
		}
		lines := strings.Split(modal, "\n")
		start := 0
		if len(lines) > modalHeight {
			for i, line := range lines {
				line = StripANSI(line)
				if strings.Contains(line, "❯ ") || strings.Contains(line, "Key: ") {
					start = min(max(0, i-modalHeight/2), len(lines)-modalHeight)
					break
				}
			}
		}
		modal = lipgloss.Place(width, modalHeight, lipgloss.Center, lipgloss.Center,
			lipgloss.NewStyle().MaxWidth(width).Render(strings.Join(lines[start:min(start+modalHeight, len(lines))], "\n")))
		if yolo != "" {
			return yolo + "\n" + modal
		}
		return modal
	}

	if !m.ready {
		return "Initializing Forge TUI...\n"
	}

	sep := " · "
	if isDumbTerminal() {
		sep = " | "
	}

	var status string
	providerInfo := ""
	if m.providerName != "" {
		if m.modelName != "" {
			providerInfo = fmt.Sprintf("[%s/%s] ", agent.RedactSecrets(m.providerName), agent.RedactSecrets(m.modelName))
		} else {
			providerInfo = fmt.Sprintf("[%s] ", agent.RedactSecrets(m.providerName))
		}
	}

	costInfo := ""
	if m.usage.UnpricedCalls > 0 || m.price.Source == "unknown" {
		costInfo = " (cost n/a)"
	} else if m.usage.Cost > 0 {
		costInfo = fmt.Sprintf(" (%s)", agent.FormatCost(m.usage.Cost, false))
	} else if m.providerName == "ollama" || m.providerName == "lmstudio" {
		costInfo = " (local)"
	}

	var modeInfo string
	if yolo == "" {
		modeInfo = fmt.Sprintf("[%s] ", m.displayMode())
	}
	if m.providerName == "mock" && m.modelName == "demo" {
		modeInfo += "[Demo] "
	}

	branchInfo := ""
	if m.branch != "" && m.width >= 80 {
		branchInfo = fmt.Sprintf("git:%s%s", agentText(m.branch), sep)
	}

	ctxStr := "ctx ?"
	if m.contextUsage.Known {
		ctxStr = fmt.Sprintf("ctx %d%%", m.contextUsage.Percent)
	}

	budgetInfo := ""
	if m.maxCostBudget > 0 {
		spent := fmt.Sprintf("$%.2f", m.runCost)
		if m.runCostUnknown {
			spent = "n/a"
		}
		budgetInfo = fmt.Sprintf("%s%s/$%.2f", sep, spent, m.maxCostBudget)
	} else if m.maxTokensBudget > 0 {
		budgetInfo = fmt.Sprintf("%s%s/%s tok", sep, formatTokenCount(m.runTokens), formatTokenCount(m.maxTokensBudget))
	}

	if m.busy() {
		label := m.activityLabel
		if m.stopping {
			label = "Stopping..."
		}
		status = m.styles.ActivityLabel.Render(label) + sep + providerInfo + modeInfo + branchInfo + ctxStr
	} else if m.ctrlCPressed {
		status = m.styles.ErrorText.Render("Press Ctrl+C again to quit")
	} else {
		label := m.activityLabel
		if m.setupRequired {
			label = "Setup required"
		}
		status = strings.TrimSpace(label + sep + providerInfo + modeInfo + branchInfo + ctxStr)
		if m.width >= 100 && m.workspaceRoot != "" {
			status += sep + agentText(filepath.Base(m.workspaceRoot))
		}
		if m.usage.InputTokens+m.usage.OutputTokens > 0 && m.width >= 80 {
			status += fmt.Sprintf("%stokens: %d in / %d out%s", sep, m.usage.InputTokens, m.usage.OutputTokens, costInfo)
		}
		status = m.styles.StatusBar.Render(status + budgetInfo)
	}

	status = truncateVisual(status, width)
	if yolo != "" {
		room := width - lipgloss.Width(yolo) - 1
		if room > 0 {
			status = yolo + " " + truncateVisual(status, room)
		} else {
			status = yolo
		}
	}

	viewport := m.viewport
	input := m.textarea.View()
	if menu := m.renderSlashMenu(); menu != "" && m.height >= 8 {
		viewport.Height = max(0, viewport.Height-strings.Count(menu, "\n")-1)
		viewport.SetYOffset(viewport.YOffset)
		input = menu + "\n" + input
	}
	if m.height <= 1 {
		if yolo != "" {
			return yolo
		}
		return strings.SplitN(input, "\n", 2)[0]
	}
	input = strings.Join(strings.Split(input, "\n")[:min(max(1, m.height-1), strings.Count(input, "\n")+1)], "\n")
	if m.height == 2 {
		return status + "\n" + strings.SplitN(input, "\n", 2)[0]
	}
	if viewport.Height == 0 {
		return status + "\n" + input
	}
	if m.height < 20 {
		return fmt.Sprintf(
			"%s\n%s\n%s",
			viewport.View(),
			status,
			input,
		)
	}

	toolToggle := "Ctrl+O: expand"
	if m.toolsExpanded {
		toolToggle = "Ctrl+O: collapse"
	}
	var help string
	if m.pendingApproval != nil {
		help = m.styles.HelpText.Render("Approval required · PgUp/PgDn details · Esc deny")
	} else if m.isStreaming {
		help = m.styles.HelpText.Render("Esc stop · PgUp/PgDn transcript · Ctrl+O tool output")
	} else if m.width < 60 {
		help = m.styles.HelpText.Render("Ctrl+K commands · Enter send · Ctrl+J newline")
	} else {
		help = m.styles.HelpText.Render(fmt.Sprintf("Ctrl+K commands · Enter send · Ctrl+J newline · %s", toolToggle))
	}
	if isDumbTerminal() {
		help = strings.ReplaceAll(help, "·", "|")
	}
	help = truncateVisual(help, width)

	// One-time project-config notice. It stays on the first screen (empty
	// transcript) and in the footer until the user sends a message.
	if len(m.securityNotices) > 0 && len(m.items) == 0 {
		help = m.styles.ToolCardError.Render(truncateVisual("SEC-6: "+agent.RedactSecrets(m.securityNotices[0]), width)) + "\n" + help
	}
	if m.auditWarning != "" {
		help = m.styles.ToolCardError.Render(truncateVisual(m.auditWarning, width)) + "\n" + help
	}

	return fmt.Sprintf(
		"%s\n%s\n%s\n%s",
		viewport.View(),
		status,
		input,
		help,
	)
}
