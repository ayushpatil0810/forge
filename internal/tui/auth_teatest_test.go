package tui_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ayushpatil0810/forge/internal/agent"

	"github.com/ayushpatil0810/forge/internal/credentials"
	"github.com/ayushpatil0810/forge/internal/llm/mock"
	_ "github.com/ayushpatil0810/forge/internal/llm/openai"

	"github.com/ayushpatil0810/forge/internal/tui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/exp/teatest"
)

func TestSetupWizardInstallsProviderAndStreamsAnswer(t *testing.T) {
	for _, tc := range []struct {
		name, option, model, key string
	}{
		{"ollama", "4", "fixture-local-model", ""},
		{"openai", "2", "fixture-hosted-model", "sk-hosted-fixture-1234567890"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("OPENAI_API_KEY", "")
			keyring := credentials.NewMockKeyring()
			credentials.SetDefaultKeyring(keyring)
			t.Cleanup(func() { credentials.SetDefaultKeyring(nil) })

			const answer = "The configured provider returned this fixture answer."
			requests := make(chan struct{}, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct{ Model string }
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Model != tc.model || r.URL.Path != "/v1/chat/completions" {
					t.Errorf("unexpected provider request: path=%q model=%q err=%v", r.URL.Path, body.Model, err)
				}
				if tc.key != "" && (r.Header.Get("Authorization") != "Bearer "+tc.key || strings.Contains(r.URL.String(), tc.key)) {
					t.Error("credential was not confined to the authorization header")
				}
				select {
				case requests <- struct{}{}:
				default:
					t.Error("provider received another request")
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: [DONE]\n\n", answer)
			}))
			defer server.Close()

			s := agent.NewLocal(agent.Config{Provider: mock.New()})
			defer s.Close()
			m := tui.New(s, tui.DarkTheme())
			m.SetWorkspaceRoot(t.TempDir())
			m.SetSetupRequired(true)
			m.SetWizard(tui.NewWizardState())
			tm := teatest.NewTestModel(t, m, teatest.WithInitialTermSize(80, 24))
			defer func() { _ = tm.Quit() }()
			var rendered bytes.Buffer
			output := io.TeeReader(tm.Output(), &rendered)
			waitFor := func(text string) {
				t.Helper()
				teatest.WaitFor(t, output, func(b []byte) bool { return bytes.Contains(b, []byte(text)) }, teatest.WithDuration(10*time.Second))
			}
			typeText := func(text string) {
				tm.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
			}
			enter := tea.KeyMsg{Type: tea.KeyEnter}
			typeText(tc.option)
			tm.Send(enter)
			if tc.key != "" {
				waitFor("Enter API Key for OPENAI")
				typeText(tc.key)
				waitFor("••••")
				tm.Send(enter)
			}
			waitFor("Model ID")
			typeText(tc.model)
			tm.Send(tea.KeyMsg{Type: tea.KeyShiftTab})
			typeText(server.URL)
			tm.Send(enter)
			waitFor("[" + tc.name + "/" + tc.model + "]")
			typeText("test the configured provider")
			tm.Send(enter)
			waitFor(answer)
			select {
			case <-requests:
			default:
				t.Fatal("wizard did not install the fixture provider")
			}
			if err := tm.Quit(); err != nil {
				t.Fatal(err)
			}
			tm.WaitFinished(t, teatest.WithFinalTimeout(10*time.Second))
			if _, err := rendered.ReadFrom(tm.Output()); err != nil {
				t.Fatal(err)
			}
			config, err := os.ReadFile(filepath.Join(home, ".forge", "config.json"))
			if err != nil || !bytes.Contains(config, []byte(tc.model)) {
				t.Fatalf("configured model was not saved: %v", err)
			}
			if tc.key != "" {
				if stored, err := keyring.Get(credentials.ServiceName, tc.name); err != nil || stored != tc.key {
					t.Fatalf("credential was not stored in the keyring: %v", err)
				}
				if strings.Contains(rendered.String(), tc.key) || bytes.Contains(config, []byte(tc.key)) {
					t.Fatal("credential leaked to terminal output or saved config")
				}
			}
		})
	}
}

func TestCredentialPrecedenceDeletionAndCancelledSetup(t *testing.T) {
	mockKR := credentials.NewMockKeyring()
	credentials.SetDefaultKeyring(mockKR)
	t.Cleanup(func() { credentials.SetDefaultKeyring(nil) })
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	mgr := credentials.NewManager(mockKR)

	// 1. Keychain has existing key
	if err := mockKR.Set(credentials.ServiceName, "openai", "keychain-key-1111"); err != nil {
		t.Fatal(err)
	}
	res := mgr.Resolve("openai")
	if res.Source != credentials.SourceKeychain || res.Key != "keychain-key-1111" {
		t.Fatalf("expected keychain credential, got %+v", res)
	}

	// 2. Environment variable overrides keychain
	t.Setenv("OPENAI_API_KEY", "env-key-override-9999")
	res = mgr.Resolve("openai")
	if res.Source != credentials.SourceEnv || res.Key != "env-key-override-9999" {
		t.Fatalf("expected env credential override, got %+v", res)
	}
	t.Setenv("OPENAI_API_KEY", "")

	// 3. Logout removes key
	err := mgr.Delete("openai")
	if err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	res = mgr.Resolve("openai")
	if res.Source != credentials.SourceNone {
		t.Fatalf("expected SourceNone after logout, got %+v", res)
	}

	// 4. Esc / skip paths leave no partial state
	wiz := tui.NewWizardState()
	// User selects anthropic, types partial key, then hits Esc
	wiz.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("1")})
	wiz.Update(tea.KeyMsg{Type: tea.KeyEnter})
	wiz.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("sk-ant-partial")})
	aborted, _ := wiz.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if aborted || wiz.KeyInput != "" {
		t.Fatal("expected Esc to return to providers and discard an unsubmitted credential")
	}
	aborted, _ = wiz.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if !aborted {
		t.Fatal("expected Esc from providers to close setup")
	}

	// Assert no partial key was stored in keychain
	_, err = mockKR.Get(credentials.ServiceName, "anthropic")
	if err == nil {
		t.Fatal("expected no credential stored in keychain when user hits Esc")
	}
}
