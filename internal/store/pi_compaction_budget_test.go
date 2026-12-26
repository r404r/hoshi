package store

import (
	"context"
	"strings"
	"testing"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/pimsg"
	pisession "github.com/iamcheyan/hoshi/internal/session"
)

type budgetSummaryBackend struct{ calls int }

func (b *budgetSummaryBackend) Send(context.Context, chat.Request, func(string)) chat.Result {
	b.calls++
	return chat.Result{Text: "summary", StopReason: "stop"}
}

func TestCompactionBudgetIncludesPendingRequest(t *testing.T) {
	m, err := pisession.InMemory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := m.AppendMessage(pimsg.UserMessage(strings.Repeat("word ", 60), nil, 1)); err != nil {
			t.Fatal(err)
		}
		reply := pimsg.Message{Role: pimsg.RoleAssistant, Timestamp: 2, StopReason: "stop"}
		reply.SetContentText("answer")
		if _, err := m.AppendMessage(reply); err != nil {
			t.Fatal(err)
		}
	}
	backend := &budgetSummaryBackend{}
	p := PiConversation{Session: m, Backend: backend, Window: 1000, EstimateRequest: true}
	reserve, recent := 100, 60
	p.Settings.Compaction.ReserveTokens = &reserve
	p.Settings.Compaction.KeepRecentTokens = &recent
	req := chat.Request{Text: strings.Repeat("word ", 240), System: strings.Repeat("rule ", 80), Tools: []chat.ToolDefinition{{Name: "read", Description: strings.Repeat("parameter ", 20)}}}
	if changed, err := p.CompactIfNeeded(context.Background(), req); changed || err != nil {
		t.Fatalf("under budget: %t, %v", changed, err)
	}
	req.MaxOutput = 400
	if changed, err := p.CompactIfNeeded(context.Background(), req); !changed || err != nil || backend.calls == 0 {
		t.Fatalf("expected compaction for pending input and output budget: %t, %v", changed, err)
	}
}

func TestPiConversationIsolatedKeepsPersistenceWithoutContext(t *testing.T) {
	m, err := pisession.InMemory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.AppendMessage(pimsg.UserMessage("older prompt", nil, 1)); err != nil {
		t.Fatal(err)
	}
	request := chat.Request{}
	p := PiConversation{Session: m, Isolated: true}
	p.Bind(&request)
	if len(request.Context) != 0 || request.ProjectContext != nil {
		t.Fatalf("isolated Pi request has prior context: context=%d project=%t", len(request.Context), request.ProjectContext != nil)
	}
	current := pimsg.UserMessage("fresh prompt", nil, 2)
	if err := request.OnMessage(current); err != nil {
		t.Fatal(err)
	}
	project := m.Project().Messages
	if len(project) != 2 || project[1].Text() != "fresh prompt" {
		t.Fatalf("isolated Pi prompt was not persisted: %#v", project)
	}
	changed, err := p.CompactIfNeeded(context.Background(), chat.Request{Text: "fresh prompt"})
	if changed || err != nil {
		t.Fatalf("isolated Pi request attempted compaction: changed=%t err=%v", changed, err)
	}
}
