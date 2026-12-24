package store

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	pisession "github.com/iamcheyan/hoshi/internal/session"
)

func TestPiSessionViewPendingToolResults(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(map[bool]string{false: "empty success", true: "failure"}[failed], func(t *testing.T) {
			manager, err := pisession.InMemory(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range []string{
				`{"type":"message","id":"u","timestamp":"2026-12-13T10:00:00Z","message":{"role":"user","content":"question"}}`,
				`{"type":"message","id":"a","parentId":"u","timestamp":"2026-12-13T10:00:01Z","message":{"role":"assistant","content":[{"type":"toolCall","id":"one","name":"read","arguments":{}},{"type":"toolCall","id":"two","name":"read","arguments":{}}]}}`,
			} {
				if err := manager.AppendPreserving([]byte(entry)); err != nil {
					t.Fatal(err)
				}
			}
			calls := PiSessionView(manager).Turns[0].ToolRounds[0].Calls
			if !calls[0].Pending || !calls[1].Pending {
				t.Fatalf("unreturned calls not pending: %+v", calls)
			}
			result := `{"type":"message","id":"r","parentId":"a","timestamp":"2026-12-13T10:00:02Z","message":{"role":"toolResult","toolCallId":"two","content":"","isError":` + map[bool]string{false: "false", true: "true"}[failed] + `}}`
			if err := manager.AppendPreserving([]byte(result)); err != nil {
				t.Fatal(err)
			}
			calls = PiSessionView(manager).Turns[0].ToolRounds[0].Calls
			if !calls[0].Pending || calls[1].Pending || calls[1].Failed != failed {
				t.Fatalf("result matched wrong state: %+v", calls)
			}
		})
	}
}

func TestToolCallTracePendingCompatibility(t *testing.T) {
	var legacy ToolCallTrace
	if err := json.Unmarshal([]byte(`{"id":"old","name":"read","arguments":"{}","result":""}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.Pending {
		t.Fatal("legacy empty result became pending")
	}
	legacy.Pending = true
	encoded, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(encoded)), "pending") {
		t.Fatalf("projection-only state persisted: %s", encoded)
	}
}

func TestPiSessionViewCalculatesElapsedTurnTime(t *testing.T) {
	manager, err := pisession.InMemory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.AppendPreserving([]byte(`{"type":"message","id":"user01","parentId":null,"timestamp":"2026-12-13T10:00:00Z","message":{"role":"user","content":"question"}}`)); err != nil {
		t.Fatal(err)
	}
	if err := manager.AppendPreserving([]byte(`{"type":"message","id":"assist1","parentId":"user01","timestamp":"2026-12-13T10:00:04Z","message":{"role":"assistant","content":"answer","stopReason":"stop"}}`)); err != nil {
		t.Fatal(err)
	}
	view := PiSessionView(manager)
	if len(view.Turns) != 1 || view.Turns[0].Elapsed != 4*time.Second {
		t.Fatalf("Pi turn elapsed time not projected: %+v", view.Turns)
	}
}

func TestPiSessionViewKeepsInterleavedTextAndToolOrder(t *testing.T) {
	manager, err := pisession.InMemory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{
		`{"type":"message","id":"u","timestamp":"2026-12-13T10:00:00Z","message":{"role":"user","content":"fix it"}}`,
		`{"type":"message","id":"a1","parentId":"u","timestamp":"2026-12-13T10:00:01Z","message":{"role":"assistant","content":[{"type":"text","text":"first check"},{"type":"toolCall","id":"call1","name":"read","arguments":{"path":"a.go"}}],"stopReason":"toolUse"}}`,
		`{"type":"message","id":"r1","parentId":"a1","timestamp":"2026-12-13T10:00:02Z","message":{"role":"toolResult","toolCallId":"call1","content":"package main"}}`,
		`{"type":"message","id":"a2","parentId":"r1","timestamp":"2026-12-13T10:00:03Z","message":{"role":"assistant","content":[{"type":"text","text":"now edit"},{"type":"toolCall","id":"call2","name":"edit","arguments":{"path":"a.go"}}],"stopReason":"toolUse"}}`,
		`{"type":"message","id":"r2","parentId":"a2","timestamp":"2026-12-13T10:00:04Z","message":{"role":"toolResult","toolCallId":"call2","content":"edited","details":{"diff":"@@ -1 +1 @@\n-old\n+new"}}}`,
		`{"type":"message","id":"a3","parentId":"r2","timestamp":"2026-12-13T10:00:05Z","message":{"role":"assistant","content":"all done","stopReason":"stop"}}`,
	} {
		if err := manager.AppendPreserving([]byte(entry)); err != nil {
			t.Fatal(err)
		}
	}
	view := PiSessionView(manager)
	if len(view.Turns) != 1 {
		t.Fatalf("turns: %+v", view.Turns)
	}
	turn := view.Turns[0]
	if len(turn.Parts) != 3 || turn.Parts[0].Kind != TurnPartTools || turn.Parts[0].Round != 0 || turn.Parts[1].Kind != TurnPartTools || turn.Parts[1].Round != 1 || turn.Parts[2].Kind != TurnPartText || turn.Parts[2].Text != "all done" {
		t.Fatalf("unexpected interleaved parts: %+v", turn.Parts)
	}
	if len(turn.ToolRounds) != 2 || turn.ToolRounds[0].Text != "first check" || turn.ToolRounds[1].Text != "now edit" || turn.ToolRounds[0].Calls[0].Result != "package main" || turn.ToolRounds[1].Calls[0].Preview != "@@ -1 +1 @@\n-old\n+new" {
		t.Fatalf("unexpected tool rounds: %+v", turn.ToolRounds)
	}
	if turn.Assistant != "first check\nnow edit\nall done" {
		t.Fatalf("assistant aggregation changed unexpectedly: %q", turn.Assistant)
	}
}
