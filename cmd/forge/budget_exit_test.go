package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ayushpatil0810/forge/internal/agent"
	"github.com/ayushpatil0810/forge/internal/config"
	"github.com/ayushpatil0810/forge/internal/credentials"
	"github.com/ayushpatil0810/forge/internal/session"
	"github.com/zalando/go-keyring"
)

func TestBudget_UnknownPriceRefusesToStartWithExitCode2(t *testing.T) {
	resetCLIFlags()
	t.Cleanup(resetCLIFlags)

	t.Setenv("FORGE_WORKSPACE_ROOT", t.TempDir())
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test-key")
	_ = keyring.Set(credentials.ServiceName, "anthropic", "sk-ant-test-key")
	t.Cleanup(func() { _ = keyring.Delete(credentials.ServiceName, "anthropic") })

	cmd := newRootCmd()
	// Set model to custom-unknown-model with --max-cost
	cmd.SetArgs([]string{
		"run",
		"--provider", "anthropic",
		"--model", "my-custom-unlisted-model",
		"--max-cost", "5.0",
		"hello",
	})

	err := cmd.ExecuteContext(context.Background())
	if err == nil {
		t.Fatal("expected error when cost budget is set for model with unknown pricing")
	}

	exitErr, ok := err.(ExitCodeError)
	if !ok {
		t.Fatalf("expected ExitCodeError, got %T: %v", err, err)
	}
	if exitErr.Code != 2 {
		t.Fatalf("expected exit code 2, got %d (err: %v)", exitErr.Code, exitErr)
	}
	if !strings.Contains(err.Error(), "unknown pricing") && !strings.Contains(err.Error(), "--max-tokens") {
		t.Fatalf("expected error message to mention unknown pricing and --max-tokens, got: %v", err)
	}
}

func TestBudget_HeadlessExitCode5(t *testing.T) {
	resetCLIFlags()
	t.Cleanup(resetCLIFlags)

	tempDir := t.TempDir()
	cmd := newRootCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)

	// Run demo with a tiny token budget of 1 token so it immediately exceeds
	cmd.SetArgs([]string{
		"run",
		"--demo",
		"--yes",
		"--root", tempDir,
		"--output", "json",
		"--max-tokens", "1",
		"say hello",
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := cmd.ExecuteContext(ctx)
	if err == nil {
		t.Fatal("expected error with exit code 5 when budget is exceeded")
	}

	exitErr, ok := err.(ExitCodeError)
	if !ok {
		t.Fatalf("expected ExitCodeError, got %T: %v", err, err)
	}
	if exitErr.Code != 5 {
		t.Fatalf("expected exit code 5, got %d (err: %v)", exitErr.Code, exitErr)
	}

	// Verify JSON output format
	var out headlessJSONOutput
	if jsonErr := json.Unmarshal(stdout.Bytes(), &out); jsonErr == nil {
		if out.Status != "budget_exceeded" {
			t.Fatalf("expected status 'budget_exceeded', got %q", out.Status)
		}
	}
}

func TestBudget_HeadlessUsesSavedRates(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("OPENAI_API_KEY", "fixture-api-key")
	dbPath := filepath.Join(home, "sessions.db")
	t.Setenv("FORGE_SESSIONS_PATH", dbPath)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"Done"}}]}`+"\n\n"+
			`data: {"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":2}}`+"\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	if err := config.SaveUserModel("openai", "fixture-priced", server.URL, 0, 1_000_000, 1_000_000); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		model    string
		flags    []string
		cost     float64
		unpriced int
	}{
		{model: "fixture-priced", flags: []string{"--max-cost", "0.01"}, cost: 12},
		{model: "fixture-unpriced", unpriced: 1},
	} {
		t.Run(tc.model, func(t *testing.T) {
			resetCLIFlags()
			t.Cleanup(resetCLIFlags)
			cmd := newRootCmd()
			args := []string{"run", "--root", home, "--provider", "openai", "--model", tc.model, "--base-url", server.URL, "--output", "json"}
			args = append(args, tc.flags...)
			cmd.SetArgs(append(args, "hello"))

			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = reader.Close() }()
			oldStdout := os.Stdout
			os.Stdout = writer
			defer func() { os.Stdout = oldStdout }()
			runErr := cmd.ExecuteContext(context.Background())
			_ = writer.Close()
			os.Stdout = oldStdout

			wantStatus := "completed"
			if tc.cost > 0 {
				wantStatus = "budget_exceeded"
				var exit ExitCodeError
				if !errors.As(runErr, &exit) || exit.Code != 5 {
					t.Fatalf("expected exit 5 at saved prices, got %v", runErr)
				}
			} else if runErr != nil {
				t.Fatal(runErr)
			}
			var out headlessJSONOutput
			if err := json.NewDecoder(reader).Decode(&out); err != nil {
				t.Fatal(err)
			}
			if out.Status != wantStatus || out.Usage != (agent.Usage{InputTokens: 10, OutputTokens: 2, Cost: tc.cost, UnpricedCalls: tc.unpriced}) {
				t.Fatalf("expected %s with reported usage and selected cost, got %s %+v", wantStatus, out.Status, out.Usage)
			}
			store, err := session.NewStore(dbPath)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = store.Close() }()
			resumed, err := session.LoadResumedSession(context.Background(), store, out.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			if resumed.TotalUsage != out.Usage {
				t.Fatalf("persisted usage %+v differs from headless output %+v", resumed.TotalUsage, out.Usage)
			}
			sessions, err := store.ListSessions(context.Background(), session.CanonicalWorkspace(home), false)
			if err != nil {
				t.Fatal(err)
			}
			index := slices.IndexFunc(sessions, func(s session.SessionSummary) bool { return s.ID == out.SessionID })
			if index < 0 || sessions[index].TotalCost != tc.cost || sessions[index].UnpricedCalls != tc.unpriced {
				t.Fatalf("session listing did not retain the expected cost and unknown count: %+v", sessions)
			}
		})
	}
}

func TestHeadlessRefusesModelSwitch_WhenHistoryExceedsWindow(t *testing.T) {
	resetCLIFlags()
	t.Cleanup(resetCLIFlags)

	ws := t.TempDir()
	store, err := session.NewStore("")
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	defer func() { _ = store.Close() }()

	ctx := context.Background()
	sessionID := "test-session-exceeds-window"
	_ = store.CreateSession(ctx, session.SessionRecord{
		ID:        sessionID,
		Workspace: session.CanonicalWorkspace(ws),
		Provider:  "mock",
		Model:     "mock-model",
		Title:     "Session with long history",
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	})

	longContent := strings.Repeat("This is a long sentence for token estimation. ", 50)
	_ = store.SaveMessage(ctx, session.MessageRecord{
		ID:        "msg_1",
		SessionID: sessionID,
		Role:      "user",
		Content:   longContent,
		CreatedAt: time.Now(),
	})
	_ = store.SaveMessage(ctx, session.MessageRecord{
		ID:        "msg_2",
		SessionID: sessionID,
		Role:      "assistant",
		Content:   longContent,
		CreatedAt: time.Now(),
	})

	cmd := newRootCmd()
	cmd.SetArgs([]string{
		"run",
		"--demo",
		"--resume", sessionID,
		"--root", ws,
		"--context-window", "50",
		"continue",
	})

	err = cmd.ExecuteContext(ctx)
	if err == nil {
		t.Fatal("expected error when session history exceeds context window")
	}

	exitErr, ok := err.(ExitCodeError)
	if !ok {
		t.Fatalf("expected ExitCodeError, got %T: %v", err, err)
	}
	if exitErr.Code != 1 {
		t.Fatalf("expected exit code 1, got %d (err: %v)", exitErr.Code, exitErr)
	}
	if !strings.Contains(err.Error(), "exceeds model context window") {
		t.Fatalf("expected error message to mention context window, got: %v", err)
	}
}

func TestStreamJSON_CompactionEvents(t *testing.T) {
	started := agent.Event{
		Type: agent.EventCompactionStarted,
		CompactionStart: &agent.CompactionStartedPayload{
			Tier:   1,
			Reason: "threshold_exceeded",
		},
	}
	data, err := json.Marshal(started)
	if err != nil {
		t.Fatalf("Marshal failed: %v", err)
	}
	if !strings.Contains(string(data), `"type":"CompactionStarted"`) || !strings.Contains(string(data), `"tier":1`) || !strings.Contains(string(data), `"reason":"threshold_exceeded"`) {
		t.Fatalf("unexpected stream-json payload: %s", string(data))
	}

	finished := agent.Event{
		Type: agent.EventCompactionFinished,
		CompactionDone: &agent.CompactionFinishedPayload{
			Tier:         2,
			TokensBefore: 50000,
			TokensAfter:  20000,
			OK:           true,
		},
	}
	data, err = json.Marshal(finished)
	if err != nil {
		t.Fatalf("Marshal failed: %v", err)
	}
	if !strings.Contains(string(data), `"type":"CompactionFinished"`) || !strings.Contains(string(data), `"tokens_before":50000`) {
		t.Fatalf("unexpected stream-json payload: %s", string(data))
	}
}
