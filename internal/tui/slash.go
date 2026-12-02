package tui

import "strings"

var slashCommands = []string{
	"/settings", "/model", "/models", "/provider", "/auth", "/cost", "/budget",
	"/compact", "/mode", "/policy", "/sessions", "/resume", "/checkpoints", "/restore", "/undo",
}

func (m Model) slashChoices() []string {
	input := m.textarea.Value()
	if m.slashDismissed || m.isStreaming || m.turnPending || m.checkpointPending || !strings.HasPrefix(input, "/") || strings.ContainsAny(input, " \t\r\n") {
		return nil
	}
	var choices []string
	for _, command := range slashCommands {
		if strings.HasPrefix(command, input) {
			choices = append(choices, command)
		}
	}
	return choices
}

func (m Model) renderSlashMenu() string {
	choices := m.slashChoices()
	if len(choices) == 0 {
		return ""
	}
	var sb strings.Builder
	cursor := min(m.slashCursor, len(choices)-1)
	rows := max(1, min(5, m.height/5))
	start := max(0, cursor-rows+1)
	for i := start; i < min(start+rows, len(choices)); i++ {
		if i == cursor {
			sb.WriteString(m.styles.Selected.Render(truncateVisual("❯ "+choices[i], m.width)))
		} else {
			sb.WriteString(truncateVisual("  "+choices[i], m.width))
		}
		sb.WriteByte('\n')
	}
	sb.WriteString(m.styles.HelpText.Render(truncateVisual("↑/↓: move · Enter: run · Tab: complete · Esc: close", max(1, m.width))))
	return sb.String()
}
