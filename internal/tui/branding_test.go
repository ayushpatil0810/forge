package tui_test

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ayushpatil0810/forge/internal/agent"
	"github.com/ayushpatil0810/forge/internal/llm/mock"
	"github.com/ayushpatil0810/forge/internal/permission"
	"github.com/ayushpatil0810/forge/internal/tui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

func TestForgeBannerAndStatusOnResize(t *testing.T) {
	t.Setenv("TERM", "dumb")
	s := agent.NewLocal(agent.Config{Provider: mock.New()})
	defer s.Close()
	th, err := tui.LoadTheme("forge-dark")
	if err != nil {
		t.Fatal(err)
	}
	m := tui.New(s, th)
	for _, size := range []struct {
		w, h int
		mark string
	}{
		{4, 24, ""}, {5, 24, "Forge"}, {19, 24, "Forge"}, {40, 24, "Forge"},
		{70, 24, ".===========.     Forge"}, {80, 10, "Forge"}, {120, 10, "Forge"},
		{120, 18, ".===========.     Forge"}, {120, 24, "===-==. -========."},
	} {
		t.Run(fmt.Sprintf("%dx%d", size.w, size.h), func(t *testing.T) {
			model, _ := m.Update(tea.WindowSizeMsg{Width: size.w, Height: size.h})
			m = model.(tui.Model)
			view := tui.StripANSI(m.View())
			if size.mark != "" && !strings.Contains(view, size.mark) || size.mark == "" && strings.Contains(view, "Forge") {
				t.Fatalf("unexpected banner at size %+v:\n%s", size, view)
			}
			assertViewSize(t, view, size.w, size.h)
		})
	}

	for i := 0; i < 6; i++ {
		model, _ := m.Update(tea.KeyMsg{Type: tea.KeyTab})
		m = model.(tui.Model)
		if s.Mode() == permission.ModeYOLO {
			t.Fatal("Tab enabled YOLO")
		}
	}
	s.SetMode(permission.ModeYOLO)
	model, _ := m.Update(tea.WindowSizeMsg{Width: 5, Height: 4})
	if !strings.Contains(tui.StripANSI(model.View()), "YOLO") {
		t.Fatalf("missing YOLO warning:\n%s", model.View())
	}
	m = model.(tui.Model)
	m.SetWizard(tui.NewWizardState())
	assertViewSize(t, m.View(), 5, 4)
	if !strings.Contains(tui.StripANSI(m.View()), "YOLO") {
		t.Fatal("setup hid the YOLO warning")
	}
}

func TestForgeApprovalAndCheckpointShowEngineData(t *testing.T) {
	s := agent.NewLocal(agent.Config{Provider: mock.New()})
	defer s.Close()
	th, _ := tui.LoadTheme("forge-light")
	m := tui.New(s, th)
	model, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	model, _ = model.Update(agent.Event{
		Type:    agent.EventCheckpointCreated,
		Checkpt: &agent.CheckpointCreatedPayload{ID: "chk_from_event", Files: []string{"src/界.go"}},
	})
	model, _ = model.Update(agent.Event{
		Type: agent.EventApprovalRequested,
		Approval: &agent.ApprovalRequestedPayload{
			ID: "call_from_event", Tool: "edit_file", Path: "src/界.go",
			Diff: "-旧\n+新", IsProtected: true,
		},
	})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("e")})
	view := tui.StripANSI(model.View())
	for _, want := range []string{"chk_from_event", "call_from_event", "src/界.go", "-旧", "+新", "Protected path", "[Esc] Cancel"} {
		if !strings.Contains(view, want) {
			t.Errorf("view missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "Always allow") {
		t.Fatal("protected request offered a persistent allow")
	}
	model, _ = model.Update(tea.WindowSizeMsg{Width: 19, Height: 9})
	modelAtTop, _ := model.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	if model.View() == modelAtTop.View() {
		t.Fatal("approval viewport did not scroll")
	}
	assertViewSize(t, modelAtTop.View(), 19, 9)
}

func TestForgeComposerKeepsMultilinePasteOnResize(t *testing.T) {
	s := agent.NewLocal(agent.Config{Provider: mock.New()})
	defer s.Close()
	th, _ := tui.LoadTheme("forge-dark")
	m := tui.New(s, th)
	model, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("界面\ncafe\u0301"), Paste: true})
	model, _ = model.Update(tea.WindowSizeMsg{Width: 19, Height: 9})
	view := tui.StripANSI(model.View())
	if !strings.Contains(view, "界面") || !strings.Contains(view, "cafe\u0301") {
		t.Fatalf("composer lost pasted text:\n%s", view)
	}
	assertViewSize(t, view, 19, 9)
}

func TestForgeColorProfiles(t *testing.T) {
	previous := lipgloss.ColorProfile()
	defer lipgloss.SetColorProfile(previous)
	for _, tt := range []struct {
		profile termenv.Profile
		want    string
	}{
		{termenv.TrueColor, "38;2;255;120;0"},
		{termenv.ANSI256, "\x1b[38;5;"},
		{termenv.ANSI, "\x1b["},
		{termenv.Ascii, ""},
	} {
		t.Run(tt.profile.Name(), func(t *testing.T) {
			lipgloss.SetColorProfile(tt.profile)
			s := agent.NewLocal(agent.Config{Provider: mock.New()})
			defer s.Close()
			th, _ := tui.LoadTheme("forge-dark")
			m := tui.New(s, th)
			model, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
			view := model.View()
			if tt.want != "" && !strings.Contains(view, tt.want) || tt.want == "" && strings.ContainsRune(view, '\x1b') {
				t.Fatalf("unexpected ANSI for %s: %q", tt.profile.Name(), view)
			}
			if tt.profile == termenv.ANSI && strings.Contains(view, "38;5;") {
				t.Fatal("ANSI 16 terminal got 256-color output")
			}
			model, _ = model.Update(agent.Event{
				Type:  agent.EventTokenDelta,
				Token: &agent.TokenDeltaPayload{Text: "```go\nvar count = 7\n```"},
			})
			model, _ = model.Update(agent.Event{Type: agent.EventDone})
			view = model.View()
			if !strings.Contains(tui.StripANSI(view), "var count = 7") {
				t.Fatalf("code fence contents missing: %q", tui.StripANSI(view))
			}
			if tt.profile == termenv.ANSI && strings.Contains(view, "38;5;") ||
				tt.profile == termenv.Ascii && strings.ContainsRune(view, '\x1b') {
				t.Fatalf("code fence exceeded %s profile", tt.profile.Name())
			}
		})
	}
	lipgloss.SetColorProfile(termenv.TrueColor)
	for _, env := range []struct{ name, value string }{{"NO_COLOR", "1"}, {"TERM", "dumb"}} {
		t.Run(env.name, func(t *testing.T) {
			t.Setenv(env.name, env.value)
			th, err := tui.LoadTheme("forge-light")
			if err != nil || th.Name != "monochrome" || lipgloss.ColorProfile() != termenv.TrueColor {
				t.Fatalf("monochrome selection leaked profile or returned %q: %v", th.Name, err)
			}
			if out := tui.NewStyles(th).UserPrompt.Render("Forge"); out != "Forge" {
				t.Fatalf("monochrome emitted ANSI: %q", out)
			}
		})
	}
}

func assertViewSize(t *testing.T, view string, width, height int) {
	t.Helper()
	lines := strings.Split(tui.StripANSI(view), "\n")
	if len(lines) > height || !utf8.ValidString(view) {
		t.Fatalf("invalid or too tall at %dx%d:\n%s", width, height, view)
	}
	for _, line := range lines {
		if lipgloss.Width(line) > width {
			t.Errorf("line exceeds %d cells: %q", width, line)
		}
	}
}
