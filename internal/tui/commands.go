package tui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/ayushpatil0810/forge/internal/agent"
	"github.com/ayushpatil0810/forge/internal/config"
	"github.com/ayushpatil0810/forge/internal/credentials"
	"github.com/ayushpatil0810/forge/internal/llm"
	"github.com/ayushpatil0810/forge/internal/permission"
	"github.com/ayushpatil0810/forge/internal/session"

	tea "github.com/charmbracelet/bubbletea"
)

type action struct{ command, label, category string }

var actions = []action{
	{"/models", "Switch model", "Models"},
	{"/settings", "Configure providers and model defaults", "Providers"},
	{"/sessions", "Browse saved sessions", "Sessions"},
	{"/new", "Start a fresh conversation", "Sessions"},
	{"/diff", "Review workspace changes", "Workspace"},
	{"/checkpoints", "Browse checkpoint history", "Workspace"},
	{"/undo", "Restore the previous checkpoint", "Workspace"},
	{"/restore", "Restore an identified checkpoint", "Workspace"},
	{"/context", "Inspect context usage", "Context"},
	{"/compact", "Compact conversation context", "Context"},
	{"/mode", "Change permission mode", "Permissions"},
	{"/policy", "Inspect permission policy", "Permissions"},
	{"/provider", "Inspect or switch provider", "Providers"},
	{"/auth", "Inspect credential sources", "Providers"},
	{"/model", "Inspect or switch model by ID", "Models"},
	{"/resume", "Resume a session by ID", "Sessions"},
	{"/cost", "Inspect session usage and cost", "Usage"},
	{"/budget", "Set a run budget", "Usage"},
	{"/help", "Show keyboard shortcuts", "Help"},
}

func matchesQuery(text, query string) bool {
	text = strings.ToLower(text)
	for _, word := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(text, word) {
			return false
		}
	}
	return true
}

func editSearch(query string, key tea.KeyMsg) string {
	switch key.Type {
	case tea.KeyRunes, tea.KeySpace:
		runes := []rune(query + string(key.Runes))
		return string(runes[:min(96, len(runes))])
	case tea.KeyBackspace:
		runes := []rune(query)
		return string(runes[:max(0, len(runes)-1)])
	case tea.KeyCtrlU:
		return ""
	}
	return query
}

type commandPalette struct {
	query  string
	cursor int
}

func (p *commandPalette) matches() []action {
	var result []action
	for _, a := range actions {
		if matchesQuery(a.label+" "+a.command+" "+a.category, p.query) {
			result = append(result, a)
		}
	}
	return result
}

func (p *commandPalette) render(width, height int, styles Styles) string {
	columns := min(width, 76)
	lines := []string{
		styles.UserPrompt.Render("Commands"),
		styles.AssistantText.Render(truncateVisual("Search: "+agentText(p.query)+"_", columns)),
	}
	choices := p.matches()
	rows := max(1, height-4)
	start := max(0, p.cursor-rows+1)
	for i := start; i < min(start+rows, len(choices)); i++ {
		a := choices[i]
		line := a.label + "  " + a.command
		if i == p.cursor {
			lines = append(lines, styles.Selected.Render(truncateVisual("❯ "+line, columns)))
		} else {
			lines = append(lines, truncateVisual("  "+line, columns))
		}
	}
	if len(choices) == 0 {
		lines = append(lines, "No matching commands")
	}
	return strings.Join(append(lines, styles.HelpText.Render(truncateVisual("Enter run · Esc close", columns))), "\n")
}

const keyboardHelp = `Keyboard shortcuts
Ctrl+K       Search commands
Ctrl+M / Enter  Send prompt or confirm selection
Ctrl+J       Insert newline (also Alt+Enter when supported)
Alt+↑ / ↓    Recall prompts
Tab          Cycle permission mode on an empty prompt, or complete a slash command
Page Up/Down Scroll the transcript
Ctrl+O       Expand or collapse tool output
Esc          Close a menu or stop the active turn
Ctrl+C       Stop the active turn. Press twice while idle to quit.`

type compactResultMsg struct{ err error }

func openModel(provider, model, baseURL string) (llm.Provider, error) {
	cred := credentials.NewManager(nil).Resolve(provider)
	return llm.NewProvider(llm.ProviderConfig{Provider: provider, Model: model, BaseURL: baseURL, APIKey: cred.Key})
}

func (m Model) runAction(input string) (Model, tea.Cmd) {
	verb := strings.Fields(input)[0]
	if verb != "/models" && verb != "/model" && verb != "/provider" && verb != "/settings" {
		m.pendingModelSwitch = ""
	}
	switch verb {
	case "/policy":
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

	case "/mode":
		parts := strings.Fields(input)
		if len(parts) == 1 {
			m.cyclePermissionMode()
		} else {
			targetMode := permission.Mode(strings.ToLower(parts[1]))
			if targetMode == permission.ModeYOLO {
				m.items = append(m.items, errorMessage{text: "yolo mode can only be enabled at startup via --yolo"})
				m.updateViewportContent()
				return m, nil
			}
			if targetMode == permission.ModeDefault || targetMode == permission.ModeAcceptEdits || targetMode == permission.ModePlan {
				m.session.SetMode(targetMode)
			} else {
				m.items = append(m.items, errorMessage{text: "Choose ask, accept-edits, or plan."})
			}
		}
		m.updateViewportContent()
		return m, nil

	case "/checkpoints", "/undo", "/restore":
		if verb == "/restore" && len(strings.Fields(input)) != 2 {
			m.items = append(m.items, systemMessage{text: "Usage: /restore <checkpoint ID>. Use /checkpoints to see the available IDs."})
			break
		}
		if verb != "/checkpoints" {
			return m.previewRestore(input)
		}
		return m.startCheckpoint(input)

	case "/models":
		m.openModelPicker(false, "")
		return m, nil

	case "/model":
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

			if err := m.switchModel(m.providerName, targetModel, targetWindow, price, len(parts) > 2 && parts[2] == "--force"); err != nil {
				m.items = append(m.items, errorMessage{text: "Could not switch model: " + err.Error()})
			} else {
				m.items = append(m.items, systemMessage{text: fmt.Sprintf("Switched active model to %s.", targetModel)})
			}
		}
		m.updateViewportContent()
		return m, nil

	case "/compact":
		focus := strings.TrimSpace(strings.TrimPrefix(input, "/compact"))
		m.compactionMode = m.session.Mode()
		m.manualCompaction = true
		m.activityLabel = "Compacting context..."
		m.isStreaming = true
		m.updateViewportContent()
		ctx, cancel := context.WithCancel(context.Background())
		m.compactCancel = cancel
		return m, func() tea.Msg {
			defer cancel()
			err := m.session.Compact(ctx, focus)
			if errors.Is(err, agent.ErrBusy) || errors.Is(err, agent.ErrClosed) {
				return compactResultMsg{err}
			}
			return nil
		}

	case "/cost":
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

	case "/budget":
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

	case "/resume", "/sessions":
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

	case "/provider":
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
				err = m.switchModel(targetProvider, targetModel, window, price, false)
			}
			if err != nil {
				m.items = append(m.items, errorMessage{text: "Could not switch provider: " + err.Error()})
			} else {
				m.items = append(m.items, systemMessage{text: fmt.Sprintf("Using %s/%s.", targetProvider, targetModel)})
			}
		}
		m.updateViewportContent()
		return m, nil

	case "/settings":
		m.openModelPicker(true, "")
		return m, nil

	case "/auth":
		mgr := credentials.NewManager(nil)
		providers := []string{"anthropic", "openai", "gemini", "ollama", "lmstudio"}
		var sb strings.Builder
		sb.WriteString("Provider Authentication Status:\n")
		for _, p := range providers {
			if p == "ollama" || p == "lmstudio" {
				fmt.Fprintf(&sb, "• %-10s: local server (no API key; connection unchecked)\n", p)
				continue
			}
			res := mgr.Resolve(p)
			if res.Source != credentials.SourceNone && res.Key != "" {
				fmt.Fprintf(&sb, "• %-10s: credential available (%s; connection unchecked)\n", p, res.Source)
			} else {
				fmt.Fprintf(&sb, "• %-10s: unconfigured (type /settings to add a key)\n", p)
			}
		}
		m.items = append(m.items, systemMessage{text: sb.String()})
		m.updateViewportContent()
		return m, nil
	case "/help":
		m.items = append(m.items, systemMessage{text: keyboardHelp})
	case "/context":
		usage := m.contextUsage
		line := fmt.Sprintf("Context estimate: %d tokens · model limit unknown", usage.Used)
		if usage.Known {
			line = fmt.Sprintf("Context estimate: %d / %d tokens (%d%%)", usage.Used, usage.Window, usage.Percent)
		}
		m.items = append(m.items, systemMessage{text: fmt.Sprintf("%s\n%d model-visible messages. Use /compact to summarize older context.", line, len(m.session.ModelView()))})
	case "/diff":
		return m.startReview()
	case "/new":
		if err := m.newSession(); err != nil {
			m.items = append(m.items, errorMessage{text: "Could not start a new session: " + err.Error()})
		}
	default:
		m.items = append(m.items, errorMessage{text: "Unknown command " + verb + ". Press Ctrl+K to search commands."})
	}
	m.updateViewportContent()
	return m, nil
}
