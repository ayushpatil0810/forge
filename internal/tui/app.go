package tui

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/ayushpatil0810/forge/internal/agent"
	"github.com/ayushpatil0810/forge/internal/config"
	"github.com/ayushpatil0810/forge/internal/credentials"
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

func isDumbTerminal() bool {
	return os.Getenv("TERM") == "dumb" || os.Getenv("NO_COLOR") != ""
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

type userMessage struct {
	text string
}

func (u userMessage) render(_ int, _ bool, styles Styles) string {
	prompt := "❯ "
	if isDumbTerminal() {
		prompt = "> "
	}
	return styles.UserPrompt.Render(prompt + u.text)
}

type assistantMessage struct {
	rendered string
}

func (a assistantMessage) render(_ int, _ bool, _ Styles) string {
	return a.rendered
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
	return styles.ErrorText.Render(agent.RedactSecrets(e.text))
}

type systemMessage struct {
	text string
}

type checkpointMessage struct{ text string }

func (c checkpointMessage) render(_ int, _ bool, styles Styles) string {
	return styles.Checkpoint.Render(agent.RedactSecrets(c.text))
}

func (s systemMessage) render(_ int, _ bool, styles Styles) string {
	return styles.SystemInfo.Render(agent.RedactSecrets(s.text))
}

type errorCard struct {
	code     string
	message  string
	guidance string
}

func (e errorCard) render(width int, _ bool, styles Styles) string {
	boxWidth := width - 4
	if boxWidth < 40 {
		boxWidth = 40
	}
	icon := "✕"
	if isDumbTerminal() {
		icon = "[X]"
	}
	title := styles.ToolCardError.Bold(true).Render(fmt.Sprintf("%s ERROR [%s]", icon, e.code))
	msg := styles.ErrorText.Render(e.message)
	content := title + "\n" + msg
	if e.guidance != "" {
		content += "\n\n" + styles.SystemInfo.Render("[i] How to fix: "+e.guidance)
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
	spinner  spinner.Model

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
	ta.Placeholder = "Ask Forge a question or describe a change..."
	sp := spinner.New()
	if isDumbTerminal() {
		ta.Prompt = "> "
		sp.Spinner = spinner.Line
	} else {
		ta.Prompt = "❯ "
		sp.Spinner = spinner.Dot
	}
	ta.CharLimit = 16384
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
	sp.Style = styles.ActivityLabel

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
		spinner:       sp,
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
	w.initialProvider, w.initialEndpoint = m.providerName, m.baseURL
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

func openModel(provider, model, baseURL string) (llm.Provider, error) {
	cred := credentials.NewManager(nil).Resolve(provider)
	return llm.NewProvider(llm.ProviderConfig{Provider: provider, Model: model, BaseURL: baseURL, APIKey: cred.Key})
}

func (m *Model) switchModel(provider, model string, window int, price llm.PriceInfo) error {
	baseURL := ""
	if strings.EqualFold(provider, m.providerName) {
		baseURL = m.baseURL
	}
	return m.switchModelAt(provider, model, baseURL, window, price)
}

func (m *Model) switchModelAt(provider, model, baseURL string, window int, price llm.PriceInfo) error {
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
	return nil
}

func (m *Model) saveModel(provider, model, baseURL string, edits *config.UserModelEntry) error {
	if baseURL != "" {
		endpoint, err := url.Parse(baseURL)
		if err != nil || endpoint.Hostname() == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" {
			return fmt.Errorf("enter an HTTP or HTTPS endpoint without credentials, query parameters, or a fragment")
		}
		if msg := config.CheckInsecureBaseURL(baseURL); msg != "" {
			return fmt.Errorf("%s", msg)
		}
	}
	window, price, err := m.modelMetadata(provider, model, edits)
	if err != nil {
		return err
	}
	if err := m.switchModelAt(provider, model, baseURL, window, price); err != nil {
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
	m.usage = data.TotalUsage

	for _, msg := range data.Messages {
		switch msg.Role {
		case "user":
			m.items = append(m.items, userMessage{text: agent.RedactSecrets(msg.Content)})
		case "assistant":
			if msg.Content != "" {
				rendered, _ := m.renderer.Render(agent.RedactSecrets(msg.Content))
				m.items = append(m.items, assistantMessage{rendered: rendered})
			}
			if tcs, ok := data.ToolCallsByMsg[msg.ID]; ok {
				for _, tc := range tcs {
					card := NewToolCard(tc.ID, agent.RedactSecrets(tc.Name), redact.JSON(tc.Input))
					card.Status = agent.ToolOK
					if tc.Status == "error" || tc.Status == "interrupted" {
						card.Status = agent.ToolError
					}
					card.Output = agent.RedactSecrets(tc.Output)
					m.items = append(m.items, toolMessage{card: card})
					m.toolCards[tc.ID] = card
				}
			}
		}
	}

	note := session.ResumeSystemNote(data.Session.ID)
	m.items = append(m.items, systemMessage{text: note})
	m.updateViewportContent()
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
		m.spinner.Tick,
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

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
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
				m.sessionPicker = nil
				if selectedID != "" {
					if err := m.resumeSession(selectedID); err != nil {
						m.items = append(m.items, errorMessage{text: fmt.Sprintf("Failed to resume session: %v", err)})
					}
				}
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
		spCmd tea.Cmd
		cmds  []tea.Cmd
	)

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		followTail := m.ready && m.viewport.AtBottom()
		m.width = msg.Width
		m.height = msg.Height
		m.renderer.SetWidth(msg.Width - 4)

		inputHeight := min(3, max(1, msg.Height-2))
		viewportHeight := max(1, msg.Height-inputHeight-1)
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
			if m.enteringFeedback {
				if msg.Type == tea.KeyEnter {
					fb := m.feedbackText
					_ = m.session.Respond(m.pendingApproval.ID, agent.DecisionDenyWithFeedback, fb)
					m.enteringFeedback = false
					m.feedbackText = ""
					m.pendingApproval = nil
					m.textarea.Focus()
					m.updateViewportContent()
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
						m.feedbackText = m.feedbackText[:len(m.feedbackText)-1]
						m.updateViewportContent()
					}
					return m, nil
				}
				if msg.Type == tea.KeyRunes {
					if len(m.feedbackText) < 500 {
						m.feedbackText += string(msg.Runes)
						m.updateViewportContent()
					}
					return m, nil
				}
				return m, nil
			}

			if m.previewingAlwaysAllow != "" {
				switch msg.String() {
				case "y", "Y":
					_ = m.session.Respond(m.pendingApproval.ID, agent.DecisionAlwaysAllow)
					m.previewingAlwaysAllow = ""
					m.pendingApproval = nil
					m.textarea.Focus()
					m.updateViewportContent()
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
				_ = m.session.Respond(m.pendingApproval.ID, agent.DecisionAllow)
				m.pendingApproval = nil
				m.textarea.Focus()
				m.updateViewportContent()
				return m, nil
			case "a":
				if !m.pendingApproval.IsDangerous && !m.pendingApproval.IsProtected {
					_ = m.session.Respond(m.pendingApproval.ID, agent.DecisionAllowSession)
					m.pendingApproval = nil
					m.textarea.Focus()
					m.updateViewportContent()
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
				_ = m.session.Respond(m.pendingApproval.ID, agent.DecisionDeny)
				m.pendingApproval = nil
				m.textarea.Focus()
				m.updateViewportContent()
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
				_ = m.session.Respond(m.pendingApproval.ID, agent.DecisionDeny)
				m.pendingApproval = nil
				m.textarea.Focus()
				m.updateViewportContent()
				return m, nil
			case "up", "down", "pgup", "pgdown":
				m.viewport, vpCmd = m.viewport.Update(msg)
				return m, vpCmd
			default:
				return m, nil
			}
		}

		if msg.Type == tea.KeyTab && strings.TrimSpace(m.textarea.Value()) == "" {
			m.cyclePermissionMode()
			m.updateViewportContent()
			return m, nil
		}
		if choices := m.slashChoices(); len(choices) > 0 {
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
				m.textarea.SetValue(choices[min(m.slashCursor, len(choices)-1)])
				m.textarea.CursorEnd()
				m.slashCursor = 0
				return m, nil
			}
		}

		switch msg.Type {
		case tea.KeyCtrlC:
			if m.checkpointPending {
				return m, nil
			}
			if m.ctrlCPressed {
				m.session.Cancel()
				return m, tea.Quit
			}
			m.ctrlCPressed = true
			if m.isStreaming {
				m.session.Cancel()
			}
			cmds = append(cmds, tea.Tick(1500*time.Millisecond, func(time.Time) tea.Msg {
				return resetCtrlCMsg{}
			}))
			return m, tea.Batch(cmds...)

		case tea.KeyCtrlO:
			m.toolsExpanded = !m.toolsExpanded
			m.updateViewportContent()
			return m, nil

		case tea.KeyEsc:
			if m.isStreaming {
				m.session.Cancel()
				m.isStreaming = false
				m.activityLabel = "Interrupted"
				if m.currentResponse != "" {
					rendered, _ := m.renderer.Render(m.currentResponse + "\n\n*[Interrupted]*")
					m.items = append(m.items, assistantMessage{rendered: rendered})
					m.currentResponse = ""
					m.updateViewportContent()
				}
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
				input = choices[min(m.slashCursor, len(choices)-1)]
			}
			m.slashCursor, m.slashDismissed = 0, false
			shownInput := agent.RedactSecrets(input)

			if input == "/policy" || strings.HasPrefix(input, "/policy") {
				m.items = append(m.items, userMessage{text: shownInput})
				m.textarea.Reset()
				ps := m.session.PolicySet()
				if ps == nil {
					m.items = append(m.items, systemMessage{text: "No policy files configured."})
				} else {
					var sb strings.Builder
					sb.WriteString("Active Policy Rules:\n\n")
					if len(ps.UserRules) > 0 {
						sb.WriteString("User Rules (~/.forge/policy.json):\n")
						for _, r := range ps.UserRules {
							fmt.Fprintf(&sb, "  • [%s] %s\n", r.Action, r.Raw)
						}
						sb.WriteString("\n")
					} else {
						sb.WriteString("User Rules: none\n\n")
					}
					if len(ps.ProjectRules) > 0 {
						sb.WriteString("Project Rules (<workspace>/.forge/policy.json):\n")
						for _, r := range ps.ProjectRules {
							fmt.Fprintf(&sb, "  • [%s] %s\n", r.Action, r.Raw)
						}
						sb.WriteString("\n")
					} else {
						sb.WriteString("Project Rules: none\n\n")
					}
					if len(ps.Warnings) > 0 {
						sb.WriteString("Warnings:\n")
						for _, w := range ps.Warnings {
							fmt.Fprintf(&sb, "  ⚠ %s\n", w)
						}
					}
					m.items = append(m.items, systemMessage{text: strings.TrimSpace(sb.String())})
				}
				m.updateViewportContent()
				return m, nil
			}

			if input == "/mode" || strings.HasPrefix(input, "/mode ") {
				parts := strings.Fields(input)
				if len(parts) == 1 {
					m.cyclePermissionMode()
				} else {
					targetMode := permission.Mode(strings.ToLower(parts[1]))
					if targetMode == permission.ModeYOLO {
						m.items = append(m.items, errorMessage{text: "yolo mode can only be enabled at startup via --yolo"})
						m.textarea.Reset()
						m.updateViewportContent()
						return m, nil
					}
					if targetMode == permission.ModeDefault || targetMode == permission.ModeAcceptEdits || targetMode == permission.ModePlan {
						m.session.SetMode(targetMode)
					}
				}
				m.items = append(m.items, userMessage{text: shownInput})
				m.textarea.Reset()
				m.updateViewportContent()
				return m, nil
			}

			if input == "/checkpoints" || input == "/undo" || strings.Fields(input)[0] == "/restore" {
				m.items = append(m.items, userMessage{text: shownInput})
				m.textarea.Reset()
				m.checkpointPending = true
				m.activityLabel = "Working with checkpoints..."
				m.updateViewportContent()
				return m, checkpointCommand(m.session, input)
			}

			if input == "/models" {
				m.items = append(m.items, userMessage{text: shownInput})
				m.textarea.Reset()
				m.openModelPicker(false, "")
				return m, nil
			}

			if input == "/model" || strings.HasPrefix(input, "/model ") {
				m.items = append(m.items, userMessage{text: shownInput})
				m.textarea.Reset()
				parts := strings.Fields(input)
				if len(parts) == 1 {
					userCfg, _ := config.Load(config.LoadOptions{})
					savedCW := "unknown"
					savedPIn := "unknown"
					savedPOut := "unknown"
					key := config.ModelKey(m.providerName, m.modelName)
					if userCfg.Models != nil {
						if entry, ok := userCfg.Models[key]; ok {
							if entry.ContextWindow > 0 {
								savedCW = fmt.Sprintf("%d tokens", entry.ContextWindow)
							}
							if entry.PriceIn > 0 {
								savedPIn = fmt.Sprintf("$%.2f / M tokens", entry.PriceIn)
							}
							if entry.PriceOut > 0 {
								savedPOut = fmt.Sprintf("$%.2f / M tokens", entry.PriceOut)
							}
						}
					}
					msg := fmt.Sprintf("Active model: %s (provider: %s)\nSaved context window: %s\nSaved input price: %s\nSaved output price: %s",
						m.modelName, m.providerName, savedCW, savedPIn, savedPOut)
					msg += "\nType /model <id> and use the exact model ID from your provider."
					m.items = append(m.items, systemMessage{text: msg})
				} else {
					targetModel := parts[1]
					targetWindow, price, err := m.modelMetadata(m.providerName, targetModel, nil)
					if err != nil {
						m.items = append(m.items, errorMessage{text: "Could not load model settings: " + err.Error()})
						m.updateViewportContent()
						return m, nil
					}
					u := m.session.ContextUsage()
					approxTokens := u.Used
					if approxTokens == 0 {
						approxTokens = m.contextUsage.Used
					}
					if approxTokens == 0 {
						approxTokens = m.usage.InputTokens + m.usage.OutputTokens
					}
					forced := len(parts) > 2 && parts[2] == "--force"
					if targetWindow > 0 {
						if approxTokens > targetWindow {
							m.items = append(m.items, errorMessage{text: fmt.Sprintf("Cannot switch to model %q: current conversation (~%d tokens) exceeds model context window (%d tokens).", targetModel, approxTokens, targetWindow)})
							m.updateViewportContent()
							return m, nil
						}
						if approxTokens > targetWindow*8/10 && !forced && m.pendingModelSwitch != targetModel {
							m.pendingModelSwitch = targetModel
							m.items = append(m.items, systemMessage{text: fmt.Sprintf("Warning: current conversation (~%d tokens) exceeds 80%% of %s's window (%d tokens).\nRun /compact first to compact context, or type /model %s --force to switch anyway.", approxTokens, targetModel, targetWindow, targetModel)})
							m.updateViewportContent()
							return m, nil
						}
					}
					if err := m.switchModel(m.providerName, targetModel, targetWindow, price); err != nil {
						m.items = append(m.items, errorMessage{text: "Could not switch model: " + err.Error()})
					} else {
						m.items = append(m.items, systemMessage{text: fmt.Sprintf("Switched active model to %s.", targetModel)})
					}
				}
				m.updateViewportContent()
				return m, nil
			}

			if input == "/compact" || strings.HasPrefix(input, "/compact ") {
				m.items = append(m.items, userMessage{text: shownInput})
				m.textarea.Reset()
				focus := strings.TrimSpace(strings.TrimPrefix(input, "/compact"))
				m.manualCompaction = true
				m.activityLabel = "Compacting context..."
				m.isStreaming = true
				m.updateViewportContent()
				go func() {
					_ = m.session.Compact(context.Background(), focus)
				}()
				return m, nil
			}

			if input == "/cost" {
				m.items = append(m.items, userMessage{text: shownInput})
				m.textarea.Reset()
				u := m.session.Usage()
				var sb strings.Builder
				sb.WriteString("Session Usage & Cost:\n")
				fmt.Fprintf(&sb, "• Input Tokens:      %d\n", u.InputTokens)
				fmt.Fprintf(&sb, "• Output Tokens:     %d\n", u.OutputTokens)
				if u.CompactionTokens > 0 || u.UnpricedCompactions > 0 {
					fmt.Fprintf(&sb, "• Compaction Tokens: %d\n", u.CompactionTokens)
					fmt.Fprintf(&sb, "• Compaction Cost:   %s\n", agent.FormatCost(u.CompactionCost, u.UnpricedCompactions > 0))
				}
				fmt.Fprintf(&sb, "• Total Tokens:      %d\n", u.InputTokens+u.OutputTokens)
				fmt.Fprintf(&sb, "• Total Cost:        %s\n", agent.FormatCost(u.Cost, u.UnpricedCalls > 0 || m.price.Source == "unknown"))
				if m.maxCostBudget > 0 {
					remaining := agent.FormatCost(max(0, m.maxCostBudget-m.runCost), m.runCostUnknown)
					fmt.Fprintf(&sb, "• Cost Budget:       $%.2f (remaining: %s)\n", m.maxCostBudget, remaining)
				}
				if m.maxTokensBudget > 0 {
					rem := max(0, m.maxTokensBudget-m.runTokens)
					fmt.Fprintf(&sb, "• Token Budget:      %d (remaining: %d)\n", m.maxTokensBudget, rem)
				}
				m.items = append(m.items, systemMessage{text: strings.TrimSpace(sb.String())})
				m.updateViewportContent()
				return m, nil
			}

			if input == "/budget" || strings.HasPrefix(input, "/budget ") {
				m.items = append(m.items, userMessage{text: shownInput})
				m.textarea.Reset()
				parts := strings.Fields(input)
				if len(parts) == 1 {
					m.items = append(m.items, systemMessage{text: "Usage: /budget <usd-amount or token-count> (e.g. /budget $5.00 or /budget 100000)"})
				} else {
					arg := strings.TrimPrefix(parts[1], "$")
					if val, err := strconv.ParseFloat(arg, 64); err == nil {
						cost, tokens := val, 0
						if val > 1000 && !strings.Contains(parts[1], ".") && !strings.HasPrefix(parts[1], "$") {
							cost, tokens = 0, int(val)
						}
						if err := m.session.SetBudget(cost, tokens); err != nil {
							m.items = append(m.items, errorMessage{text: err.Error()})
						} else if tokens > 0 {
							m.maxTokensBudget = tokens
							m.items = append(m.items, systemMessage{text: fmt.Sprintf("Token budget set to %d tokens for this session.", tokens)})
						} else {
							m.maxCostBudget = cost
							m.items = append(m.items, systemMessage{text: fmt.Sprintf("Cost budget set to $%.2f for this session.", cost)})
						}
					} else {
						m.items = append(m.items, errorMessage{text: fmt.Sprintf("Invalid budget amount %q", parts[1])})
					}
				}
				m.updateViewportContent()
				return m, nil
			}

			if input == "/resume" || input == "/sessions" || strings.HasPrefix(input, "/resume ") {
				m.items = append(m.items, userMessage{text: shownInput})
				m.textarea.Reset()
				parts := strings.Fields(input)
				if m.store == nil || m.noSession {
					m.items = append(m.items, errorMessage{text: "Session storage is unavailable."})
				} else if len(parts) > 1 {
					if err := m.resumeSession(parts[1]); err != nil {
						m.items = append(m.items, errorMessage{text: fmt.Sprintf("Failed to resume session: %v", err)})
					}
				} else {
					list, err := m.store.ListSessions(context.Background(), session.CanonicalWorkspace(m.workspaceRoot), false)
					if err != nil {
						m.items = append(m.items, errorMessage{text: fmt.Sprintf("failed to list sessions: %v", err)})
					} else {
						m.sessionPicker = NewSessionPicker(list)
					}
				}
				m.updateViewportContent()
				return m, nil
			}

			if strings.HasPrefix(input, "/provider") {
				m.items = append(m.items, userMessage{text: shownInput})
				m.textarea.Reset()
				parts := strings.Fields(input)
				if len(parts) == 1 {
					var sb strings.Builder
					sb.WriteString("Supported Providers:\n")
					for _, p := range []string{"anthropic", "openai", "gemini", "ollama", "lmstudio"} {
						marker := "  "
						if p == m.providerName {
							marker = "• [active] "
						}
						fmt.Fprintf(&sb, "%s%s\n", marker, p)
					}
					sb.WriteString("\nUse /provider <name> to pick a saved model, or /provider <name> <model ID> to switch directly.")
					m.items = append(m.items, systemMessage{text: sb.String()})
				} else if len(parts) == 2 {
					m.openModelPicker(false, strings.ToLower(parts[1]))
				} else {
					targetProvider := strings.ToLower(parts[1])
					targetModel := parts[2]
					window, price, err := m.modelMetadata(targetProvider, targetModel, nil)
					if err == nil {
						err = m.switchModel(targetProvider, targetModel, window, price)
					}
					if err != nil {
						m.items = append(m.items, errorMessage{text: "Could not switch provider: " + err.Error()})
					} else {
						m.items = append(m.items, systemMessage{text: fmt.Sprintf("Using %s/%s.", targetProvider, targetModel)})
					}
				}
				m.updateViewportContent()
				return m, nil
			}

			if input == "/settings" {
				m.items = append(m.items, userMessage{text: shownInput})
				m.textarea.Reset()
				m.openModelPicker(true, "")
				return m, nil
			}

			if strings.HasPrefix(input, "/auth") {
				m.items = append(m.items, userMessage{text: shownInput})
				m.textarea.Reset()
				mgr := credentials.NewManager(nil)
				providers := []string{"anthropic", "openai", "gemini", "ollama", "lmstudio"}
				var sb strings.Builder
				sb.WriteString("Provider Authentication Status:\n")
				for _, p := range providers {
					if p == "ollama" || p == "lmstudio" {
						fmt.Fprintf(&sb, "• %-10s: ready (local server, no key needed)\n", p)
						continue
					}
					res := mgr.Resolve(p)
					if res.Source != credentials.SourceNone && res.Key != "" {
						fmt.Fprintf(&sb, "• %-10s: authenticated (%s, masked: %s)\n", p, res.Source, credentials.MaskKey(res.Key))
					} else {
						fmt.Fprintf(&sb, "• %-10s: unconfigured (type /settings to add a key)\n", p)
					}
				}
				m.items = append(m.items, systemMessage{text: sb.String()})
				m.updateViewportContent()
				return m, nil
			}

			if m.setupRequired {
				m.textarea.Reset()
				m.items = append(m.items, systemMessage{text: "Choose a model before sending a message."})
				m.SetWizard(NewWizardState())
				m.updateViewportContent()
				return m, nil
			}

			m.items = append(m.items, userMessage{text: shownInput})
			m.textarea.Reset()
			m.isStreaming = true
			if m.providerName == "ollama" || m.providerName == "lmstudio" {
				m.activityLabel = "Loading model..."
			} else {
				m.activityLabel = "Thinking..."
			}
			m.currentResponse = ""
			m.updateViewportContent()

			if m.store != nil && !m.noSession {
				if err := m.store.UpdateSessionModel(context.Background(), m.session.ID(), m.providerName, m.modelName); err != nil {
					m.isStreaming = false
					m.activityLabel = "Ready"
					m.items = append(m.items, errorMessage{text: "Could not save the active model for this session: " + err.Error()})
					m.updateViewportContent()
					return m, nil
				}
				msgID := fmt.Sprintf("msg_%d_u", time.Now().UnixNano())
				_ = m.store.SaveMessage(context.Background(), session.MessageRecord{
					ID:        msgID,
					SessionID: m.session.ID(),
					Role:      "user",
					Content:   input,
					CreatedAt: time.Now(),
				})
				_ = m.store.UpdateSessionTitle(context.Background(), m.session.ID(), input)
			}

			if err := m.session.Send(context.Background(), input); err != nil {
				m.isStreaming = false
				m.items = append(m.items, errorMessage{text: "Send error: " + err.Error()})
				m.updateViewportContent()
			} else {
				m.turnPending = true
			}
			return m, nil
		}

	case resetCtrlCMsg:
		m.ctrlCPressed = false

	case checkpointResultMsg:
		m.checkpointPending = false
		m.activityLabel = "Ready"
		m.items = append(m.items, msg.item)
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
				if m.activityLabel == "Thinking..." || m.activityLabel == "Loading model..." || m.activityLabel == "Ready" {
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
					if m.store != nil && !m.noSession {
						asstMsgID := fmt.Sprintf("msg_%d_a", time.Now().UnixNano())
						_ = m.store.SaveMessage(context.Background(), session.MessageRecord{
							ID:        asstMsgID,
							SessionID: m.session.ID(),
							Role:      "assistant",
							Content:   m.currentResponse,
							CreatedAt: time.Now(),
						})
					}
					m.currentResponse = ""
				}
				tc := NewToolCard(ev.ToolStart.ID, ev.ToolStart.Name, ev.ToolStart.Input)
				m.toolCards[tc.ID] = tc
				m.items = append(m.items, toolMessage{card: tc})
				m.activityLabel = fmt.Sprintf("Running %s...", tc.Name)
				if m.store != nil && !m.noSession {
					_ = m.store.SaveToolCall(context.Background(), session.ToolCallRecord{
						ID:        ev.ToolStart.ID,
						Name:      ev.ToolStart.Name,
						Input:     ev.ToolStart.Input,
						Status:    "running",
						CreatedAt: time.Now(),
					})
				}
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
					m.updateViewportContent()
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
					if m.store != nil && !m.noSession {
						_ = m.store.SaveToolCall(context.Background(), session.ToolCallRecord{
							ID:         ev.ToolDone.ID,
							Status:     string(ev.ToolDone.Status),
							Output:     tc.Output,
							DurationMs: ev.ToolDone.DurationMs,
						})
					}
					m.updateViewportContent()
				}
			}

		case agent.EventApprovalRequested:
			if ev.Approval != nil {
				m.pendingApproval = ev.Approval
				m.showApprovalDiff = true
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

		case agent.EventCompactionFinished:
			if m.manualCompaction {
				m.manualCompaction = false
				m.isStreaming = false
				m.activityLabel = "Ready"
			} else {
				m.activityLabel = "Thinking..."
			}
			if ev.CompactionDone != nil {
				if ev.CompactionDone.OK {
					line := fmt.Sprintf("Compacted context: %s → %s tokens",
						formatTokenCount(ev.CompactionDone.TokensBefore),
						formatTokenCount(ev.CompactionDone.TokensAfter),
					)
					m.items = append(m.items, systemMessage{text: line})
				} else if ev.CompactionDone.Error != "" {
					m.items = append(m.items, errorMessage{text: fmt.Sprintf("Compaction failed: %s", ev.CompactionDone.Error)})
				}
				m.updateViewportContent()
			}

		case agent.EventDone:
			m.isStreaming = false
			m.turnPending = false
			m.pendingApproval = nil
			m.textarea.Focus()
			m.activityLabel = "Ready"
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
				if m.store != nil && !m.noSession {
					asstMsgID := fmt.Sprintf("msg_%d_a", time.Now().UnixNano())
					_ = m.store.SaveMessage(context.Background(), session.MessageRecord{
						ID:        asstMsgID,
						SessionID: m.session.ID(),
						Role:      "assistant",
						Content:   m.currentResponse,
						CreatedAt: time.Now(),
					})
				}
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
			m.pendingApproval = nil
			m.textarea.Focus()
			m.activityLabel = "Error"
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
	m.textarea, tiCmd = m.textarea.Update(msg)
	if m.textarea.Value() != previousInput {
		m.slashCursor, m.slashDismissed = 0, false
	}
	m.viewport, vpCmd = m.viewport.Update(msg)
	m.spinner, spCmd = m.spinner.Update(msg)
	cmds = append(cmds, tiCmd, vpCmd, spCmd)

	return m, tea.Batch(cmds...)
}

type checkpointResultMsg struct{ item messageItem }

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
			fmt.Fprintf(&sb, "• [%s] %s (%s)\n", cp.ID, cp.Message, cp.Timestamp.Format("15:04:05"))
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
	if input == "/undo" {
		_ = s.UncompactAfter(target.Timestamp)
		return checkpointMessage{text: fmt.Sprintf("Restored workspace to checkpoint %s (%s)", info.ID, target.Message)}
	}
	_ = s.UncompactAfter(info.Timestamp)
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
		modeStr := string(m.session.Mode())
		banner := renderWelcomeBanner(renderWidth, m.viewport.Height, m.version, m.providerName, m.modelName, modeStr, m.branch, m.styles)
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
		rendered, _ := m.renderer.Render(m.currentResponse)
		fullText.WriteString(ansi.Hardwrap(rendered, renderWidth, false))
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
			modeStr := string(m.session.Mode())
			card = RenderApprovalCard(m.pendingApproval, modeStr, m.showApprovalDiff, renderWidth, m.styles)
		}
		fullText.WriteString(card)
	}

	wasBottom := m.viewport.AtBottom()
	m.viewport.SetContent(fullText.String())
	if wasBottom || m.isStreaming {
		m.viewport.GotoBottom()
	}
}

func (m Model) View() string {
	width := max(1, m.width)
	yolo := ""
	if m.session != nil && m.session.Mode() == permission.ModeYOLO {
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
	if m.wizard != nil {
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
		modeInfo = fmt.Sprintf("[%s] ", m.session.Mode())
	}
	if m.providerName == "mock" && m.modelName == "demo" {
		modeInfo += "[Demo] "
	}

	branchInfo := ""
	if m.branch != "" && m.width >= 80 {
		branchInfo = fmt.Sprintf("git:%s%s", m.branch, sep)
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

	if m.isStreaming || m.checkpointPending {
		status = fmt.Sprintf("%s%s%s%s%s%s %s", modeInfo, providerInfo, branchInfo, ctxStr, sep, m.spinner.View(), m.activityLabel)
	} else if m.ctrlCPressed {
		status = m.styles.ErrorText.Render("Press Ctrl+C again to quit")
	} else {
		if m.width < 70 {
			status = m.styles.StatusBar.Render(fmt.Sprintf("%s%s%s%s%s%d/%d%s%s", modeInfo, m.modelName, sep, ctxStr, sep, m.usage.InputTokens, m.usage.OutputTokens, costInfo, budgetInfo))
		} else {
			status = m.styles.StatusBar.Render(fmt.Sprintf("%s%s%s%s%s%s%stokens: %d in / %d out%s%s", modeInfo, providerInfo, branchInfo, ctxStr, sep, m.activityLabel, sep, m.usage.InputTokens, m.usage.OutputTokens, costInfo, budgetInfo))
		}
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
		return input
	}
	if m.height == 2 {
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
	if m.width < 60 {
		help = m.styles.HelpText.Render("Enter: send · Tab: mode · Esc: cancel · Ctrl+C: quit")
	} else {
		help = m.styles.HelpText.Render(fmt.Sprintf("Enter: send · Alt+Enter: newline · Tab: mode · Esc: cancel · %s · Ctrl+C: quit", toolToggle))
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
