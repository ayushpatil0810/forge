package tui

import "strings"

func (m Model) slashChoices() []action {
	input := m.textarea.Value()
	if m.slashDismissed || m.literalInput || m.isStreaming || m.turnPending || m.checkpointPending || !strings.HasPrefix(input, "/") || strings.ContainsAny(input, " \t\r\n") {
		return nil
	}
	var choices []action
	for _, a := range actions {
		if a.command == input {
			choices = append([]action{a}, choices...)
		} else if strings.HasPrefix(a.command, input) {
			choices = append(choices, a)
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
			sb.WriteString(m.styles.Selected.Render(truncateVisual("❯ "+choices[i].command+"  "+choices[i].label, m.width)))
		} else {
			sb.WriteString(truncateVisual("  "+choices[i].command+"  "+choices[i].label, m.width))
		}
		sb.WriteByte('\n')
	}
	sb.WriteString(m.styles.HelpText.Render(truncateVisual("↑/↓: move · Enter: run · Tab: complete · Esc: close", max(1, m.width))))
	return sb.String()
}
