package tui

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ayushpatil0810/forge/internal/agent"
	"github.com/ayushpatil0810/forge/internal/llm/mock"
	"github.com/ayushpatil0810/forge/internal/session"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func keyText(value string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(value)} }

func TestTranscriptSeparatesTurnsAndResumedHistory(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	s := agent.NewLocal(agent.Config{Provider: mock.New()})
	defer s.Close()
	m := New(s, DarkTheme())
	model, _ := m.Update(tea.WindowSizeMsg{Width: 36, Height: 28})
	m = model.(Model)
	m.RestoreSession(&session.ResumedSessionData{
		Session: session.SessionRecord{ID: "saved-session"},
		Messages: []session.MessageRecord{
			{Role: "user", Content: "Previous question"},
			{Role: "assistant", Content: "Previous answer"},
		},
	})
	model, _ = m.Update(keyText("New question"))
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	view := StripANSI(model.View())
	boundary := "You " + strings.Repeat("-", 32)
	if strings.Count(view, boundary) != 2 {
		t.Fatalf("expected a width-fitting divider for each turn:\n%s", view)
	}
	before, after, found := strings.Cut(view, "Resumed session --------------------")
	if !found || !strings.Contains(before, "Previous answer") || !strings.Contains(after, "New question") {
		t.Fatalf("resumed history and new turns were not separated:\n%s", view)
	}
	for _, line := range strings.Split(view, "\n") {
		if lipgloss.Width(line) > 36 {
			t.Fatalf("transcript line exceeds terminal width: %q", line)
		}
	}
	t.Logf("Rendered 36-column transcript:\n%s", view)
}

func TestCommandPalettePreservesDraftAndInterruptGate(t *testing.T) {
	s := agent.NewLocal(agent.Config{Provider: mock.New()})
	defer s.Close()
	m := New(s, DarkTheme())
	update := func(msg tea.Msg) {
		newModel, _ := m.Update(msg)
		m = newModel.(Model)
	}
	update(tea.WindowSizeMsg{Width: 80, Height: 24})
	update(keyText("Draft from the developer"))
	update(tea.KeyMsg{Type: tea.KeyCtrlK})
	update(keyText("context inspect"))
	update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.textarea.Value() != "Draft from the developer" || !strings.Contains(StripANSI(m.View()), "Context estimate") {
		t.Fatal("palette action lost the draft or failed to run")
	}
	m.isStreaming, m.turnPending = true, true
	update(tea.KeyMsg{Type: tea.KeyEsc})
	update(agent.Event{Type: agent.EventTokenDelta, Token: &agent.TokenDeltaPayload{Text: "late token"}})
	update(tea.KeyMsg{Type: tea.KeyCtrlK})
	if !m.stopping || m.palette != nil || !strings.Contains(StripANSI(m.View()), "Stopping") {
		t.Fatal("a late token or input bypassed the cancellation transition")
	}
	update(agent.Event{Type: agent.EventDone, Done: &agent.DonePayload{Reason: "cancelled"}})
	if m.busy() || m.activityLabel != "Interrupted" || m.textarea.Value() != "Draft from the developer" {
		t.Fatal("terminal event did not restore idle state and draft")
	}
}

func TestBracketedPasteStaysLiteral(t *testing.T) {
	s := agent.NewLocal(agent.Config{Provider: mock.New()})
	defer s.Close()
	m := New(s, DarkTheme())
	paste := keyText("/settings\x1b[2J")
	paste.Paste = true
	model, _ := m.Update(paste)
	m = model.(Model)
	if got := m.textarea.Value(); got != "/settings" || len(m.slashChoices()) != 0 || !m.literalInput {
		t.Fatalf("unexpected paste state for %q", got)
	}
	m.pendingApproval = &agent.ApprovalRequestedPayload{ID: "pending"}
	paste.Runes = []rune("y")
	model, _ = m.Update(paste)
	if model.(Model).pendingApproval == nil {
		t.Fatal("a pasted letter must never approve a tool")
	}
}

func TestLocalModelDiscovery(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		_, _ = fmt.Fprint(w, `{"data":[{"id":"z"},{"id":"a"},{"id":"z"},{"id":"bad\u001b[2J"}]}`)
	}))
	models, err := fetchProviderModels(context.Background(), "ollama", server.URL+"/v1")
	server.Close()
	if err != nil || !slices.Equal(models, []string{"a", "z"}) {
		t.Fatalf("discovered %v, %v", models, err)
	}
	if _, err := fetchProviderModels(context.Background(), "lmstudio", server.URL); err == nil || !strings.Contains(err.Error(), "unreachable") {
		t.Fatalf("unreachable server error was %v", err)
	}
}

func TestSessionSearchByTitleAndProvider(t *testing.T) {
	picker := NewSessionPicker([]session.SessionSummary{{ID: "one", Title: "Git status", Provider: "openai"}, {ID: "two", Title: "Local setup", Provider: "ollama"}})
	picker.Update(keyText("setup ollama"))
	id, done, _ := picker.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !done || id != "two" {
		t.Fatalf("unexpected selection %s (done %t)", id, done)
	}
}

func TestCloudModelDiscoveryUsesProviderCredentialsAndRejectsRedirects(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "fixture-gemini-key")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models" || r.Header.Get("x-goog-api-key") != "fixture-gemini-key" {
			http.Error(w, "unexpected request", http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprint(w, `{"models":[{"name":"models/chat-fixture","supportedGenerationMethods":["generateContent"]},{"name":"models/embedding-fixture","supportedGenerationMethods":["embedContent"]}]}`)
	}))
	defer server.Close()
	models, err := fetchProviderModels(context.Background(), "gemini", server.URL)
	if err != nil || !slices.Equal(models, []string{"chat-fixture"}) {
		t.Fatalf("discovered %v, %v", models, err)
	}
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, server.URL+"/v1beta/models", http.StatusFound)
	}))
	defer redirect.Close()
	if _, err := fetchProviderModels(context.Background(), "gemini", redirect.URL); err == nil || !strings.Contains(err.Error(), "302") {
		t.Fatalf("discovery followed a redirect: %v", err)
	}
}

func TestReviewSeparatesRecordedEditsAndStagedPatch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git is unavailable")
	}
	root := t.TempDir()
	t.Cleanup(func() {
		_ = filepath.WalkDir(filepath.Join(root, ".git", "objects"), func(path string, entry os.DirEntry, err error) error {
			if err == nil && entry.Type().IsRegular() {
				_ = os.Chmod(path, 0o666)
			}
			return err
		})
	})
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s (%v)", args, out, err)
		}
	}
	git("init", "-q")
	path := filepath.Join(root, "staged.txt")
	if err := os.WriteFile(path, []byte("staged version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "staged.txt")
	if err := os.WriteFile(path, []byte("unstaged version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := NewToolCard("fixture", "edit_file", `{"path":"different.txt"}`)
	tool.Status = agent.ToolOK
	m := Model{workspaceRoot: root, items: []messageItem{toolMessage{card: tool}}}
	_, cmd := m.startReview()
	result := cmd().(reviewResultMsg).text
	if !strings.Contains(result, "Edit different.txt") || !strings.Contains(result, "+staged version") || strings.Contains(result, "unstaged version") {
		t.Fatalf("incorrect review provenance:\n%s", result)
	}
}
