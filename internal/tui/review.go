package tui

import (
	"context"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/ayushpatil0810/forge/internal/agent"
	"github.com/ayushpatil0810/forge/internal/session"
	tea "github.com/charmbracelet/bubbletea"
)

type reviewResultMsg struct{ text string }

func (m Model) startReview() (Model, tea.Cmd) {
	lines := []string{"Workspace changes", "Successful Forge edits recorded in this session:"}
	for _, item := range m.items {
		tool, ok := item.(toolMessage)
		if ok && tool.card.Status == agent.ToolOK && (tool.card.Name == "edit_file" || tool.card.Name == "write_file") {
			lines = append(lines, "  "+tool.card.Summary)
			if tool.card.Diff != "" {
				lines = append(lines, tool.card.Diff)
			}
		}
	}
	if len(lines) == 2 {
		lines = append(lines, "  No successful file edits recorded.")
	}
	m.checkpointPending = true
	m.activityLabel = "Reading workspace changes…"
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// Inspect the index and objects without invoking worktree filters or external diff drivers.
		cmd := exec.CommandContext(ctx, "git", "--no-optional-locks", "-c", "core.fsmonitor=false", "diff", "--cached", "--no-ext-diff", "--no-textconv", "--no-renames", "--ignore-submodules=all", "--")
		cmd.Dir = m.workspaceRoot
		cmd.Env = append(cmd.Environ(), "GIT_NO_LAZY_FETCH=1")
		lines = append(lines, "", "Staged Git diff (may include changes from anyone):")
		pipe, err := cmd.StdoutPipe()
		if err == nil {
			err = cmd.Start()
		}
		if err == nil {
			const limit = 64 << 10
			data, readErr := io.ReadAll(io.LimitReader(pipe, limit+1))
			if len(data) > limit {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				return reviewResultMsg{strings.Join(lines, "\n") + "\n" + string(data[:limit]) + "\nPreview capped at 64 KiB. Run git diff --cached for the full patch."}
			}
			err = cmd.Wait()
			if err == nil && readErr == nil {
				if len(data) == 0 {
					return reviewResultMsg{strings.Join(append(lines, "No staged changes. Use git status to inspect unstaged and untracked files."), "\n")}
				}
				return reviewResultMsg{strings.Join(lines, "\n") + "\n" + strings.TrimSpace(string(data))}
			}
		}
		return reviewResultMsg{strings.Join(append(lines, "Staged diff unavailable. Check that Git is installed and the workspace is a Git repository."), "\n")}
	}
}

func (m *Model) newSession() error {
	ctx := context.Background()
	id := session.GenerateSessionID()
	saved := m.store != nil && !m.noSession
	if saved {
		now := time.Now()
		if err := m.store.CreateSession(ctx, session.SessionRecord{
			ID: id, Workspace: session.CanonicalWorkspace(m.workspaceRoot), Provider: m.providerName, Model: m.modelName, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return err
		}
	}
	if err := m.session.Resume(agent.ResumeState{ID: id}); err != nil {
		if saved {
			_ = m.store.DeleteSession(ctx, id)
		}
		return err
	}
	m.items = []messageItem{systemMessage{text: "Started a new conversation in this workspace."}}
	m.toolCards = make(map[string]*ToolCard)
	m.usage = agent.Usage{}
	m.contextUsage = m.session.ContextUsage()
	m.currentResponse, m.pendingModelSwitch, m.activityLabel = "", "", "Ready"
	m.promptHistory, m.historyIndex, m.historyDraft = nil, 0, ""
	return nil
}
