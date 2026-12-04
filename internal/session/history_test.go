package session_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/ayushpatil0810/forge/internal/agent"
	"github.com/ayushpatil0810/forge/internal/llm"
	"github.com/ayushpatil0810/forge/internal/session"
)

func TestInteractiveHistoryRestoresToolLinksWithoutReplaying(t *testing.T) {
	ctx := context.Background()
	store, err := session.NewStore(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	const sessionID = "interactive-fixture"
	now := time.Now()
	if err := store.CreateSession(ctx, session.SessionRecord{ID: sessionID, Provider: "mock", Model: "demo", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	call := llm.ToolCall{ID: "same-provider-call", Name: "read_file", Input: []byte(`{"path":"notes.txt"}`)}
	for _, id := range []string{"assistant-a", "assistant-b"} {
		err := store.SaveHistory(ctx, sessionID, llm.Message{ID: id, Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{call}}, "", agent.ToolFinishedPayload{})
		if err != nil {
			t.Fatal(err)
		}
		if id == "assistant-a" {
			result := agent.ToolFinishedPayload{Status: agent.ToolOK, Result: "the contents", DurationMs: 14}
			msg := llm.Message{ID: "tool-a", Role: llm.RoleTool, ToolCallID: call.ID, Text: result.Result}
			if err := store.SaveHistory(ctx, sessionID, msg, id, result); err != nil {
				t.Fatal(err)
			}
		}
	}
	data, err := session.LoadResumedSession(ctx, store, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	a := data.ToolCallsByMsg["assistant-a"]
	b := data.ToolCallsByMsg["assistant-b"]
	if len(a) != 1 || len(b) != 1 || a[0].ID == b[0].ID || a[0].DurationMs != 14 || b[0].Status != "pending" {
		t.Fatalf("saved tools lost their association or status: %v %v", a, b)
	}
	if len(data.History) != 5 || data.History[1].ID != "tool-a" || data.History[1].ToolCallID != a[0].ID || data.History[3].ToolCallID != b[0].ID || !data.History[3].IsError {
		t.Fatalf("unexpected recovered history: %+v", data.History)
	}
}
