package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ayushpatil0810/forge/internal/agent"
	tea "github.com/charmbracelet/bubbletea"
)

type restoreConfirmation struct {
	input   string
	preview *agent.RestorePreview
	offset  int
}

type restorePreviewMsg struct {
	input   string
	preview agent.RestorePreview
	err     error
}

func (m Model) previewRestore(input string) (Model, tea.Cmd) {
	chk := m.session.Checkpointer()
	if chk == nil {
		m.items = append(m.items, systemMessage{text: "Checkpoints are disabled for this workspace."})
		m.updateViewportContent()
		return m, nil
	}
	previewer, ok := chk.(agent.CheckpointPreviewer)
	if !ok {
		m.confirmRestore = &restoreConfirmation{input: input}
		return m, nil
	}
	m.checkpointPending = true
	m.activityLabel = "Preparing checkpoint preview…"
	return m, func() tea.Msg {
		ctx := context.Background()
		parts := strings.Fields(input)
		id := ""
		if parts[0] == "/undo" {
			list, err := chk.List(ctx, 2)
			if err != nil {
				return restorePreviewMsg{err: err}
			}
			if len(list) == 0 {
				return restorePreviewMsg{err: errors.New("no checkpoints recorded yet")}
			}
			id = list[len(list)-1].ID
		} else {
			id = parts[1]
		}
		preview, err := previewer.PreviewRestore(ctx, id)
		return restorePreviewMsg{input: "/restore " + id, preview: preview, err: err}
	}
}

func (c *restoreConfirmation) render(width, height int, styles Styles) string {
	if height <= 2 {
		return styles.Warning.Render(truncateVisual("Restore? y / Esc", width))
	}
	lines := []string{styles.Warning.Render(truncateVisual("Restore checkpoint · "+agentText(c.input), width))}
	if height > 5 {
		lines = append(lines, "Workspace files may be replaced. Forge saves a recovery checkpoint.", "Conversation messages and external effects remain.")
	}
	if c.preview == nil {
		lines = append(lines, "Affected files are unavailable for this checkpoint backend.")
	} else {
		files := c.preview.Files
		lines = append(lines, fmt.Sprintf("%d affected files (A add · M modify · D delete)", len(files)))
		rows := max(0, height-len(lines)-1)
		start := min(c.offset, max(0, len(files)-rows))
		lines = append(lines, files[start:min(start+rows, len(files))]...)
	}
	lines = append(lines, "y restore · Esc cancel · ↑/↓ scroll")
	for i, line := range lines {
		if i != 0 {
			lines[i] = truncateVisual(agentText(line), width)
		}
	}
	return strings.Join(lines, "\n")
}
