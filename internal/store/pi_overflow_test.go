package store

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/pimsg"
	pisession "github.com/iamcheyan/hoshi/internal/session"
)

func TestLlamaOverflowDuringToolLoop(t *testing.T) {
	for _, tc := range []struct {
		name            string
		disabled, again bool
		wantCalls       int
	}{
		{"recover", false, false, 4}, {"stop after one retry", false, true, 4}, {"disabled", true, false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const overflow = `{"error":{"code":400,"type":"exceed_context_size_error","message":"request (32977 tokens) exceeds the available context size (32768 tokens)","n_ctx":32768,"n_prompt_tokens":32977}}`
			var calls, tools atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				s := string(body)
				switch calls.Add(1) {
				case 1:
					fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"call1","type":"function","function":{"name":"read","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
				case 2:
					if !strings.Contains(s, "read marker") {
						t.Error("missing tool result")
					}
					w.WriteHeader(400)
					fmt.Fprint(w, overflow)
				case 3:
					if !strings.Contains(s, "context summarization assistant") || !strings.Contains(s, "older marker") {
						t.Error("missing summary input")
					}
					fmt.Fprint(w, `{"choices":[{"message":{"content":"checkpoint"},"finish_reason":"stop"}]}`)
				case 4:
					if !strings.Contains(s, "checkpoint") || strings.Contains(s, "older marker") || strings.Count(s, "current marker") != 1 || strings.Count(s, "read marker") != 1 {
						t.Error("incorrect retry projection")
					}
					if tc.again {
						w.WriteHeader(400)
						fmt.Fprint(w, overflow)
						return
					}
					fmt.Fprint(w, `{"choices":[{"message":{"content":"done"},"finish_reason":"stop"}]}`)
				default:
					t.Error("unbounded retry")
					w.WriteHeader(400)
				}
			}))
			defer server.Close()
			m, err := pisession.InMemory(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if _, err = m.AppendMessage(pimsg.UserMessage("older marker", nil, 1)); err != nil {
				t.Fatal(err)
			}
			backend := chat.NewOpenAI(server.URL+"/v1/chat/completions", false)
			pc := PiConversation{Session: m, Backend: backend, Window: 32768}
			enabled := !tc.disabled
			pc.Settings.Compaction.Enabled = &enabled
			req := chat.Request{Model: "fixture", Text: "current marker", Tools: []chat.ToolDefinition{{Name: "read"}}, ToolHandler: func(context.Context, chat.ToolCall) (string, error) { tools.Add(1); return "read marker", nil }}
			pc.Bind(&req)
			res := backend.Send(t.Context(), req, nil)
			if int(calls.Load()) != tc.wantCalls || tools.Load() != 1 || (res.Err != nil) != (tc.disabled || tc.again) || (res.Err == nil && res.Text != "done") {
				t.Fatalf("calls=%d tools=%d text=%s err=%v", calls.Load(), tools.Load(), res.Text, res.Err)
			}
			counts := map[string]int{}
			for _, e := range m.ActiveBranch() {
				counts[e.Type]++
			}
			want := 1
			if tc.disabled {
				want = 0
			}
			if counts[pisession.TypeCompaction] != want || counts[pisession.TypeContextEdit] != want {
				t.Fatalf("unexpected entries: %v", counts)
			}
		})
	}
}
