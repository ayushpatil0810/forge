package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ayushpatil0810/forge/internal/agent"
	"github.com/ayushpatil0810/forge/internal/audit"
	"github.com/ayushpatil0810/forge/internal/llm/mock"
	"github.com/ayushpatil0810/forge/internal/permission"
	"github.com/ayushpatil0810/forge/internal/tools"
)

type auditTool struct {
	fakeReadTool
	run func() (tools.Result, error)
}

func (t auditTool) Run(context.Context, json.RawMessage) (tools.Result, error) {
	return t.run()
}

func TestToolAuditRecordsEarlyOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name string
		tool string
		want agent.ToolStatus
	}{
		{"unknown", "missing_tool", agent.ToolError},
		{"go-error", "read_file", agent.ToolError},
		{"cancelled", "read_file", agent.ToolCancelled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			path := filepath.Join(t.TempDir(), "audit.jsonl")
			tool := auditTool{run: func() (tools.Result, error) {
				if tc.want == agent.ToolCancelled {
					cancel()
				}
				return tools.Result{}, errors.New("fixture diagnostic")
			}}
			finished := runAuditedTool(t, ctx, path, tool, tc.tool)
			records, err := audit.ReadRecords(path, "", 0)
			if err != nil || len(records) < 2 {
				t.Fatalf("read audit records: %v, %v", records, err)
			}
			first, last := records[0], records[len(records)-1]
			if first.Event != "tool_requested" || first.ToolCallID != "fixture-call" || last.Event != "tool_result" || last.ToolCallID != first.ToolCallID || last.Status != string(tc.want) || last.ExitCode != nil || finished.Status != tc.want {
				t.Fatalf("unexpected audit lifecycle: request %+v, result %+v, tool %+v", first, last, finished)
			}
			if tc.name == "unknown" && first.ActionSummary != "" {
				t.Fatal("audit stored arguments for an unknown tool")
			}
			if _, err := audit.Verify(path, ""); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRequiredAuditDistinguishesPreflightFromPostActionFailure(t *testing.T) {
	for _, afterRun := range []bool{false, true} {
		name := "preflight"
		if afterRun {
			name = "post-action"
		}
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "audit.jsonl")
			if !afterRun {
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			effect := filepath.Join(t.TempDir(), "tool-effect.txt")
			tool := auditTool{run: func() (tools.Result, error) {
				if err := os.WriteFile(effect, []byte("done"), 0600); err != nil {
					return tools.Result{}, err
				}
				if err := os.Remove(path + ".state.json"); err != nil {
					return tools.Result{}, err
				}
				return tools.Result{}, os.Mkdir(path+".state.json", 0700)
			}}
			finished := runAuditedTool(t, t.Context(), path, tool, "read_file")
			_, err := os.Stat(effect)
			if afterRun {
				if err != nil || finished.Status != agent.ToolError || !strings.Contains(finished.Error, "Side effects may already have occurred") {
					t.Fatalf("expected visible post-action failure: %+v, effect: %v", finished, err)
				}
			} else if !os.IsNotExist(err) || finished.Status != agent.ToolDenied || !strings.Contains(finished.Error, "blocked before execution") {
				t.Fatalf("expected denial before execution: %+v, effect: %v", finished, err)
			}
		})
	}
}

func runAuditedTool(t *testing.T, ctx context.Context, path string, tool auditTool, name string) *agent.ToolFinishedPayload {
	t.Helper()
	s := agent.NewLocal(agent.Config{
		Provider:    mock.New(mock.Turn{mock.ToolUse("fixture-call", name, nil)}, mock.Turn{mock.Text("done")}),
		Tools:       tools.NewRegistry(tool),
		AuditLogger: audit.New(audit.Config{Enabled: true, Required: true, Path: path}),
		Policy:      permission.Policy{Mode: permission.ModeAcceptEdits},
	})
	defer s.Close()
	if err := s.Send(ctx, "run the test tool"); err != nil {
		t.Fatal(err)
	}
	finished := next(t, s, agent.EventToolFinished)
	next(t, s, agent.EventDone)
	return finished.ToolDone
}
