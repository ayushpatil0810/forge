package agent_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/ayushpatil0810/forge/internal/agent"
	"github.com/ayushpatil0810/forge/internal/llm/mock"
	"github.com/ayushpatil0810/forge/internal/policy"
	"github.com/ayushpatil0810/forge/internal/tools"
)

type recordedBash struct {
	tools.Bash
	ran chan string
}

func (b recordedBash) Run(_ context.Context, raw json.RawMessage) (tools.Result, error) {
	var input struct{ Command string }
	if err := json.Unmarshal(raw, &input); err != nil {
		return tools.Result{}, err
	}
	b.ran <- input.Command
	return tools.Result{Output: "fixture output"}, nil
}

func TestAlwaysAllowDoesNotApproveOtherBash(t *testing.T) {
	dir := t.TempDir()
	set, err := policy.Load(filepath.Join(dir, "policy.json"), filepath.Join(dir, "missing.json"))
	if err != nil {
		t.Fatal(err)
	}
	p := mock.New(
		mock.Turn{mock.ToolUse("c1", "bash", map[string]any{"command": "echo alpha"})},
		mock.Turn{mock.ToolUse("c2", "bash", map[string]any{"command": "echo beta"})},
		mock.Turn{mock.Text("done")},
	)
	bash := recordedBash{Bash: tools.Bash{Root: dir, Shell: tools.DetectShell("")}, ran: make(chan string, 2)}
	s := agent.NewLocal(agent.Config{
		Provider:  p,
		Tools:     tools.NewRegistry(bash),
		PolicySet: set,
	})
	defer s.Close()
	if err := s.Send(context.Background(), "run two commands"); err != nil {
		t.Fatal(err)
	}

	first := next(t, s, agent.EventApprovalRequested)
	if err := s.Respond(first.Approval.ID, agent.DecisionAlwaysAllow); err != nil {
		t.Fatal(err)
	}
	fin := next(t, s, agent.EventToolFinished)
	if fin.ToolDone == nil || fin.ToolDone.Status != agent.ToolOK {
		t.Fatalf("first command status: %+v", fin.ToolDone)
	}
	select {
	case command := <-bash.ran:
		if command != "echo alpha" {
			t.Fatalf("unexpected command: %q", command)
		}
	default:
		t.Fatal("approved command did not run")
	}

	second := next(t, s, agent.EventApprovalRequested)
	if second.Approval == nil || second.Approval.Command != "echo beta" {
		t.Fatalf("expected a fresh approval for echo beta, got %+v", second.Approval)
	}
	if err := s.Respond(second.Approval.ID, agent.DecisionDeny); err != nil {
		t.Fatal(err)
	}
	next(t, s, agent.EventDone)
	select {
	case command := <-bash.ran:
		t.Fatalf("denied command ran: %q", command)
	default:
	}
}
