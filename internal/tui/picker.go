package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/ayushpatil0810/forge/internal/agent"
	"github.com/ayushpatil0810/forge/internal/session"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// SessionPicker manages the interactive session resumption picker.
type SessionPicker struct {
	Sessions []session.SessionSummary
	Cursor   int
	Width    int
	NowFunc  func() time.Time
	query    string
	status   string
}

func (p *SessionPicker) now() time.Time {
	if p.NowFunc != nil {
		return p.NowFunc()
	}
	return time.Now()
}

func NewSessionPicker(sessions []session.SessionSummary) *SessionPicker {
	return &SessionPicker{
		Sessions: sessions,
		Cursor:   0,
		Width:    80,
	}
}

func (p *SessionPicker) Update(msg tea.Msg) (selectedID string, done bool, cmd tea.Cmd) {
	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return "", false, nil
	}

	choices := p.matches()
	switch keyMsg.String() {
	case "esc", "ctrl+c":
		return "", true, nil
	case "up":
		if p.Cursor > 0 {
			p.Cursor--
		}
	case "down":
		if p.Cursor < len(choices)-1 {
			p.Cursor++
		}
	case "enter":
		if len(choices) > 0 && p.Cursor < len(choices) {
			return choices[p.Cursor].ID, true, nil
		}
	default:
		p.query = editSearch(p.query, keyMsg)
		p.Cursor, p.status = 0, ""
	}
	return "", false, nil
}

func (p *SessionPicker) Render(width int, styles Styles) string {
	return p.render(width, len(p.Sessions)+10, styles)
}

func (p *SessionPicker) render(width, height int, styles Styles) string {
	box := fitPanel(styles.BorderBox.Padding(1, 2), min(width, 110))
	columns := max(1, min(width, 110)-box.GetHorizontalFrameSize())
	var sb strings.Builder
	title := styles.UserPrompt.Render(truncateVisual("Resume session", columns))
	sb.WriteString(title + "\n")
	sb.WriteString(truncateVisual("Search: "+agentText(p.query)+"_", columns) + "\n\n")

	if len(p.Sessions) == 0 {
		sb.WriteString(styles.SystemInfo.Render("No previous sessions recorded for this workspace.") + "\n\n")
		sb.WriteString(styles.UserPrompt.Render("Press Esc to return to terminal."))
		return box.Render(sb.String())
	}

	choices := p.matches()
	if len(choices) == 0 {
		sb.WriteString("No matching sessions.\n")
	}

	detail := ansi.Wrap(p.status, columns, "")
	rows := max(1, height-10-strings.Count(detail, "\n"))
	start := max(0, p.Cursor-rows+1)
	for i := start; i < min(start+rows, len(choices)); i++ {
		s := choices[i]
		prefix := "  "
		if i == p.Cursor {
			prefix = "❯ "
		}

		timeStr := s.UpdatedAt.Format("Jan 02 15:04")
		if p.now().Sub(s.UpdatedAt) < 24*time.Hour {
			timeStr = s.UpdatedAt.Format("15:04:05")
		}

		titleText := s.Title
		if titleText == "" {
			titleText = "Untitled session"
		}
		line := fmt.Sprintf("%s%s · %s/%s · %d messages · %s · %s · %s",
			prefix, agentText(titleText), agentText(s.Provider), agentText(s.Model), s.MessageCount,
			timeStr, agent.FormatCost(s.TotalCost, s.UnpricedCalls > 0), s.ID)

		if i == p.Cursor {
			sb.WriteString(styles.Selected.Render(truncateVisual(line, columns)) + "\n")
		} else {
			sb.WriteString(styles.AssistantText.Render(truncateVisual(line, columns)) + "\n")
		}
	}

	if detail != "" {
		sb.WriteString("\n" + styles.ErrorText.Render(detail))
	}
	sb.WriteString("\n" + styles.HelpText.Render(truncateVisual("↑/↓ move · Enter resume · Esc close", columns)))

	content := sb.String()
	return box.Render(content)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// RenderPickerInPlace places the rendered session picker into the center of the terminal.
func RenderPickerInPlace(p *SessionPicker, width, height int, styles Styles) string {
	rendered := p.render(width, height, styles)
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, rendered)
}

func (p *SessionPicker) matches() []session.SessionSummary {
	if p.query == "" {
		return p.Sessions
	}
	var results []session.SessionSummary
	for _, s := range p.Sessions {
		if matchesQuery(s.Title+" "+s.ID+" "+s.Provider+"/"+s.Model, p.query) {
			results = append(results, s)
		}
	}
	return results
}
