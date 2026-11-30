package agent_test

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ayushpatil0810/forge/internal/agent"
	"github.com/ayushpatil0810/forge/internal/audit"
	"github.com/ayushpatil0810/forge/internal/llm"
	"github.com/ayushpatil0810/forge/internal/llm/mock"
)

func TestBudget_StopsAtCostLimit(t *testing.T) {
	// Call 1: spend $0.06 (exceeds $0.05 budget)
	p := mock.New(
		mock.Turn{
			mock.Usage(1000, 0),
			mock.Text("First response"),
			mock.Usage(1000, 100),
		},
		mock.Turn{
			mock.Usage(1000, 100),
			mock.Text("Second response should not happen"),
		},
	)
	p.StrictValidator = true

	s := agent.NewLocal(agent.Config{
		Provider:      p,
		Price:         llm.ResolvePriceInfo("mock", "mock-model", 50, 100),
		MaxCostBudget: 0.05,
	})
	defer s.Close()

	ctx := context.Background()
	for _, prompt := range []string{"First turn", "Blocked turn"} {
		if err := s.Send(ctx, prompt); err != nil {
			t.Fatal(err)
		}
		events := drainEvents(s)
		if done := events[len(events)-1].Done; done == nil || done.Reason != "budget_exceeded" {
			t.Fatalf("expected budget exceeded, got %+v", done)
		}
	}
	u := s.Usage()
	if len(p.Requests) != 1 || u.InputTokens != 1000 || u.OutputTokens != 100 || math.Abs(u.Cost-0.06) > 1e-9 {
		t.Fatalf("expected one priced response with usage 1000/100 and cost $0.06, got %d requests and %+v", len(p.Requests), u)
	}
}

func TestBudget_CompactionChargesSelectedRatesBeforeNextRequest(t *testing.T) {
	var history []llm.Message
	for range 3 {
		history = append(history, llm.Message{Role: llm.RoleUser, Text: "Previous task request"},
			llm.Message{Role: llm.RoleAssistant, Text: "Previous task completed"})
	}
	p := mock.New(mock.Turn{mock.Usage(10, 0), mock.Text("Summary"), mock.Usage(10, 2)})
	s := agent.NewLocal(agent.Config{
		Provider: p, History: history, KeepRecentTurns: 1,
		ContextWindow: 1000, Tier1Threshold: 0.01, Tier2Threshold: 0.02,
		Price: llm.ResolvePriceInfo("mock", "mock-model", 1_000_000, 1_000_000), MaxCostBudget: 0.01,
	})
	defer s.Close()
	if err := s.Send(context.Background(), "Continue"); err != nil {
		t.Fatal(err)
	}
	events := drainEvents(s)
	if done := events[len(events)-1].Done; done == nil || done.Reason != "budget_exceeded" {
		t.Fatalf("expected compaction to exhaust the budget, got %+v", done)
	}
	u := s.Usage()
	if len(p.Requests) != 1 || u.CompactionTokens != 12 || u.CompactionCost != 12 || u.Cost != 12 {
		t.Fatalf("expected to charge one compaction and no turn, got %d requests and %+v", len(p.Requests), u)
	}
}

func TestBudget_ModelSwitchKeepsCostAndUsesNewRates(t *testing.T) {
	first := mock.New(mock.Turn{mock.Usage(500_000, 500_000), mock.Text("First model")})
	second := mock.New(mock.Turn{mock.Usage(500_000, 500_000), mock.Text("Second model")})
	s := agent.NewLocal(agent.Config{Provider: first, Price: llm.ResolvePriceInfo("mock", "first", 1, 1), MaxCostBudget: 8})
	defer s.Close()
	ctx := context.Background()
	if err := s.Send(ctx, "First"); err != nil {
		t.Fatal(err)
	}
	drainEvents(s)
	if err := s.SetProvider(second, 0, llm.PriceInfo{Source: "unknown"}); err == nil {
		t.Fatal("a cost budget must reject a switch to unknown pricing")
	}
	if err := s.SetProvider(second, 0, llm.ResolvePriceInfo("mock", "second", 8, 8)); err != nil {
		t.Fatal(err)
	}
	if err := s.Send(ctx, "Second"); err != nil {
		t.Fatal(err)
	}
	events := drainEvents(s)
	if done := events[len(events)-1].Done; done == nil || done.Reason != "budget_exceeded" || s.Usage().Cost != 9 {
		t.Fatalf("expected the second model to bring total cost to $9 and exhaust the budget, got %+v and %+v", s.Usage(), done)
	}
}

func TestBudget_StopsWhenBillableResponseHasNoUsage(t *testing.T) {
	p := mock.New(mock.Turn{mock.Text("Response without token counts")})
	s := agent.NewLocal(agent.Config{Provider: p, Price: llm.ResolvePriceInfo("mock", "paid", 2, 10), MaxCostBudget: 1})
	defer s.Close()
	if err := s.Send(context.Background(), "Run"); err != nil {
		t.Fatal(err)
	}
	events := drainEvents(s)
	if done := events[len(events)-1].Done; done == nil || done.Reason != "budget_exceeded" || s.Usage().UnpricedCalls != 1 {
		t.Fatalf("expected unknown cost to stop the cost-budgeted run, got %+v and %+v", s.Usage(), done)
	}
}

func TestBudget_TokensBudgetStopsAtLimit(t *testing.T) {
	// Turn 1 returns 500 input + 100 output = 600 tokens
	// Turn 2 should be blocked because max_tokens budget is 500
	p := mock.New(
		mock.Turn{
			mock.Usage(500, 100),
			mock.Text("Response 1"),
		},
		mock.Turn{
			mock.Usage(500, 100),
			mock.Text("Response 2 should be blocked"),
		},
	)
	p.StrictValidator = true

	s := agent.NewLocal(agent.Config{
		Provider:        p,
		MaxTokensBudget: 500, // Budget is 500 tokens
	})
	defer s.Close()

	ctx := context.Background()
	// Turn 1
	if err := s.Send(ctx, "Turn 1 prompt"); err != nil {
		t.Fatal(err)
	}
	evs1 := drainEvents(s)

	var done1 *agent.DonePayload
	for _, ev := range evs1 {
		if ev.Type == agent.EventDone {
			done1 = ev.Done
		}
	}
	if done1 == nil || done1.Reason != "budget_exceeded" {
		t.Fatalf("expected budget_exceeded after turn 1 exceeding token budget, got: %+v", done1)
	}

	// Turn 2 attempt should immediately finish with budget_exceeded
	if err := s.Send(ctx, "Turn 2 prompt"); err != nil {
		t.Fatal(err)
	}
	evs2 := drainEvents(s)

	var done2 *agent.DonePayload
	for _, ev := range evs2 {
		if ev.Type == agent.EventDone {
			done2 = ev.Done
		}
	}
	if done2 == nil || done2.Reason != "budget_exceeded" {
		t.Fatalf("expected budget_exceeded on subsequent turn, got: %+v", done2)
	}

	// Only 1 request was sent to provider (overshoot bounded to 1 call)
	if len(p.Requests) != 1 {
		t.Fatalf("expected exactly 1 call to provider (overshoot bounded to 1 call), got %d", len(p.Requests))
	}
}

func TestBudget_WarnsAt80Percent(t *testing.T) {
	// Turn returns 850 tokens against 1000 token budget (85% > 80%)
	p := mock.New(
		mock.Turn{
			mock.Usage(800, 50),
			mock.Text("Almost at budget"),
		},
	)
	p.StrictValidator = true

	s := agent.NewLocal(agent.Config{
		Provider:        p,
		MaxTokensBudget: 1000,
	})
	defer s.Close()

	ctx := context.Background()
	if err := s.Send(ctx, "Prompt"); err != nil {
		t.Fatal(err)
	}
	evs := drainEvents(s)

	found80Warn := false
	for _, ev := range evs {
		if ev.Type == agent.EventNotice && strings.Contains(ev.Notice, "80%") {
			found80Warn = true
			break
		}
	}
	if !found80Warn {
		t.Fatalf("expected 80%% budget warning notice, got events: %+v", evs)
	}
}

func TestBudget_UserCanRaiseLimitWithSetBudget(t *testing.T) {
	p := mock.New(
		mock.Turn{
			mock.Usage(500, 100),
			mock.Text("First call"),
		},
		mock.Turn{
			mock.Usage(200, 50),
			mock.Text("Second call after raising budget"),
		},
	)
	p.StrictValidator = true

	s := agent.NewLocal(agent.Config{
		Provider:        p,
		MaxTokensBudget: 500,
	})
	defer s.Close()

	ctx := context.Background()
	// Turn 1 exceeds budget
	_ = s.Send(ctx, "Turn 1")
	_ = drainEvents(s)

	// User raises budget to 2000 tokens
	if err := s.SetBudget(0, 2000); err != nil {
		t.Fatal(err)
	}

	// Turn 2 now succeeds!
	if err := s.Send(ctx, "Turn 2"); err != nil {
		t.Fatal(err)
	}
	evs2 := drainEvents(s)

	var done2 *agent.DonePayload
	for _, ev := range evs2 {
		if ev.Type == agent.EventDone {
			done2 = ev.Done
		}
	}
	if done2 == nil || done2.Reason != "completed" {
		t.Fatalf("expected completed turn after raising budget, got: %+v", done2)
	}
	if len(p.Requests) != 2 {
		t.Fatalf("expected 2 provider calls after raising budget, got %d", len(p.Requests))
	}
}

func TestBudget_SetBudgetAudited(t *testing.T) {
	tempDir := t.TempDir()
	auditPath := filepath.Join(tempDir, "audit.jsonl")
	al := audit.New(audit.Config{
		Enabled: true,
		Path:    auditPath,
		MaxMB:   10,
	})

	p := mock.New()
	s := agent.NewLocal(agent.Config{
		Provider:    p,
		AuditLogger: al,
	})
	defer s.Close()

	if err := s.SetBudget(25.00, 50000); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatalf("failed to read audit log: %v", err)
	}
	content := string(data)
	if !strings.Contains(content, "budget_raised") {
		t.Fatalf("expected audit log to record budget_raised, got:\n%s", content)
	}
	if !strings.Contains(content, "max_cost: $25.00") || !strings.Contains(content, "max_tokens: 50000") {
		t.Fatalf("expected audit log to contain budget amounts, got:\n%s", content)
	}
}
