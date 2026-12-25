package store

import (
	"context"
	"fmt"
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

// A single user turn can fill the window before the old character-based
// estimate reaches the default 20k retention target.
func TestLongToolTurnCompactsBeforeOverflow(t *testing.T) {
	m, err := pisession.InMemory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	add := func(msg pimsg.Message) {
		t.Helper()
		if _, err := m.AppendMessage(msg); err != nil {
			t.Fatal(err)
		}
	}
	add(pimsg.UserMessage("inspect this project", nil, 1))
	for i := range 12 {
		id := fmt.Sprintf("call-%d", i)
		reply := pimsg.Message{Role: pimsg.RoleAssistant, StopReason: pimsg.StopToolUse, Usage: &pimsg.Usage{TotalTokens: 3000 + i*2500}}
		reply.SetContentBlocks([]pimsg.Content{{Type: pimsg.BlockToolCall, ID: id, Name: "read", Arguments: []byte("{}")}})
		add(reply)
		result := pimsg.Message{Role: pimsg.RoleToolResult, ToolName: "read", ToolCallID: id}
		result.SetContentText(strings.Repeat("code ", 1100))
		add(result)
	}
	backend := &budgetSummaryBackend{}
	p := PiConversation{Session: m, Backend: backend, Window: 32768, EstimateRequest: true}
	if ok, err := p.CompactIfNeeded(t.Context(), chat.Request{}); err != nil || !ok {
		t.Fatalf("long tool turn: changed=%v err=%v", ok, err)
	}
	after := m.Project()
	if backend.calls != 1 || after.Messages[0].Role != pimsg.RoleCompactionSummary || after.Messages[len(after.Messages)-1].ToolCallID != "call-11" {
		t.Fatalf("unexpected summary count %d or retained range", backend.calls)
	}
	for i, msg := range after.Messages {
		if msg.Role == pimsg.RoleToolResult && (i == 0 || len(after.Messages[i-1].ToolCalls()) != 1 || after.Messages[i-1].ToolCalls()[0].ID != msg.ToolCallID) {
			t.Fatal("orphan tool result")
		}
	}
}

func TestProjectedTokensMatchPendingMessageEstimate(t *testing.T) {
	msg := pimsg.UserMessage("目录の内容 "+strings.Repeat("README ", 30), nil, 1)
	m, err := pisession.InMemory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.AppendMessage(msg); err != nil {
		t.Fatal(err)
	}
	want := chat.EstimateInput(chat.Request{Context: []pimsg.Message{msg}}) - chat.EstimateInput(chat.Request{})
	if got := PiProjectedTokens(m.Project(), m.ActiveBranch()); got != want {
		t.Fatalf("projected %d, request %d", got, want)
	}
}

func TestForcedCutInSingleToolTurn(t *testing.T) {
	var entries []pisession.ProjectedEntry
	for _, role := range []string{pimsg.RoleUser, pimsg.RoleAssistant, pimsg.RoleToolResult, pimsg.RoleAssistant, pimsg.RoleToolResult} {
		entries = append(entries, pisession.ProjectedEntry{Messages: []pimsg.Message{{Role: role}}})
	}
	if cut, turn := piCompactionCut(entries, 0, len(entries)-1, 20000, true); turn != 0 || (cut != 1 && cut != 3) {
		t.Fatalf("cut=%d turn=%d", cut, turn)
	}
	if cut, _ := piCompactionCut(entries[:1], 0, 0, 20000, true); cut != 0 {
		t.Fatal("lone user prompt must be preserved")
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
