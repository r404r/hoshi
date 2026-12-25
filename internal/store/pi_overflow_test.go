package store

import (
	"context"
	"encoding/json"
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

func TestPiCompactionKeepsActiveSend(t *testing.T) {
	for _, tc := range []struct {
		name                                      string
		batches                                   int
		history, queued, again, proactive, repeat bool
		tightBudget                               bool
	}{
		{name: "two batches", batches: 2, history: true, tightBudget: true},
		{name: "queued supplement", batches: 2, history: true, queued: true},
		{name: "image without safe cut", batches: 1},
		{name: "queued supplement without safe cut", batches: 2, queued: true},
		{name: "second overflow", batches: 2, history: true, queued: true, again: true},
		{name: "proactive after tools", batches: 2, history: true, queued: true, proactive: true},
		{name: "new call with same arguments", batches: 2, history: true, repeat: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const originalImage = "data:image/png;base64,AQID"
			const queuedImage = "data:image/png;base64,BAUG"
			const overflow = `{"error":{"code":400,"type":"exceed_context_size_error","n_ctx":32768,"n_prompt_tokens":32977}}`
			assertActive := func(messages []json.RawMessage) {
				t.Helper()
				var order []string
				for _, raw := range messages {
					var msg struct {
						Role       string          `json:"role"`
						Content    json.RawMessage `json:"content"`
						ToolCallID string          `json:"tool_call_id"`
						ToolCalls  []struct {
							ID       string `json:"id"`
							Function struct {
								Name      string `json:"name"`
								Arguments string `json:"arguments"`
							} `json:"function"`
						} `json:"tool_calls"`
					}
					if err := json.Unmarshal(raw, &msg); err != nil {
						t.Error(err)
						return
					}
					switch msg.Role {
					case "user":
						for _, prompt := range []struct{ text, image string }{
							{"initial prompt", originalImage}, {"queued prompt", queuedImage},
						} {
							if strings.Contains(string(msg.Content), prompt.text) {
								order = append(order, prompt.text)
								if !strings.Contains(string(msg.Content), prompt.image) {
									t.Errorf("lost image for %s", prompt.text)
								}
							}
						}
					case "assistant":
						for _, call := range msg.ToolCalls {
							order = append(order, call.ID)
							if call.Function.Name != "read" || call.Function.Arguments != "{}" {
								t.Errorf("changed tool call %s", call.ID)
							}
						}
					case "tool":
						order = append(order, "result "+msg.ToolCallID)
						if string(msg.Content) != fmt.Sprintf("%q", "result "+msg.ToolCallID) {
							t.Errorf("changed tool result %s", msg.ToolCallID)
						}
					}
				}
				want := []string{"initial prompt", "batch-1", "result batch-1"}
				if tc.queued {
					want = append(want, "queued prompt")
				}
				if tc.batches == 2 {
					want = append(want, "batch-2", "result batch-2")
				}
				if strings.Join(order, ", ") != strings.Join(want, ", ") {
					t.Errorf("active messages = %v, want %v", order, want)
				}
			}

			var requests, summaries, executions atomic.Int32
			toolReply := func(w http.ResponseWriter, id string) {
				fmt.Fprintf(w, `{"choices":[{"message":{"tool_calls":[{"id":%q,"type":"function","function":{"name":"read","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`, id)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload struct {
					Messages []json.RawMessage `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				encoded, _ := json.Marshal(payload.Messages)
				body := string(encoded)
				if strings.Contains(body, "context summarization assistant") {
					summaries.Add(1)
					if !strings.Contains(body, "previous turn") || strings.Contains(body, "initial prompt") || strings.Contains(body, "queued prompt") || strings.Contains(body, "result batch-") {
						t.Error("summary did not isolate previous history")
					}
					fmt.Fprint(w, `{"choices":[{"message":{"content":"prior checkpoint"},"finish_reason":"stop"}]}`)
					return
				}
				n := int(requests.Add(1))
				switch {
				case n <= tc.batches:
					toolReply(w, fmt.Sprintf("batch-%d", n))
					return
				case n == tc.batches+1 && !tc.proactive:
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprint(w, overflow)
					return
				case n == tc.batches+1 || n == tc.batches+2 && !tc.proactive:
					assertActive(payload.Messages)
					if !strings.Contains(body, "prior checkpoint") || strings.Contains(body, "previous turn") {
						t.Error("retry did not replace previous history with its checkpoint")
					}
					if tc.again {
						w.WriteHeader(http.StatusBadRequest)
						fmt.Fprint(w, overflow)
						return
					}
					if tc.repeat {
						toolReply(w, "new-call")
						return
					}
				case tc.repeat && n == tc.batches+3:
					if !strings.Contains(body, "result new-call") {
						t.Error("legitimate repeated call did not return its own result")
					}
				default:
					t.Error("unexpected additional request")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				fmt.Fprint(w, `{"choices":[{"message":{"content":"done"},"finish_reason":"stop"}]}`)
			}))
			defer server.Close()

			dir := t.TempDir()
			m, err := pisession.Create(dir, dir)
			if err != nil {
				t.Fatal(err)
			}
			if tc.history {
				if _, err := m.AppendMessage(pimsg.UserMessage("previous turn", nil, 1)); err != nil {
					t.Fatal(err)
				}
			}
			backend := chat.NewOpenAI(server.URL+"/v1/chat/completions", false)
			pc := PiConversation{Session: m, Backend: backend, Window: 32768}
			req := chat.Request{
				Model: "fixture", Text: "initial prompt", Images: []chat.Image{{Format: "png", Data: []byte{1, 2, 3}}},
				Tools: []chat.ToolDefinition{{Name: "read"}},
				ToolHandler: func(_ context.Context, call chat.ToolCall) (string, error) {
					executions.Add(1)
					return "result " + call.ID, nil
				},
			}
			if tc.queued {
				sent := false
				req.Steering = func() []chat.Prompt {
					if sent || executions.Load() == 0 {
						return nil
					}
					sent = true
					return []chat.Prompt{{Text: "queued prompt", Images: []chat.Image{{Format: "png", Data: []byte{4, 5, 6}}}}}
				}
			}
			if tc.proactive || tc.tightBudget {
				reserve, recent := pc.Window, 1
				pc.Settings.Compaction.ReserveTokens, pc.Settings.Compaction.KeepRecentTokens = &reserve, &recent
			}
			pc.Bind(&req)
			if tc.proactive {
				req.PrepareNextTurn = func(ctx context.Context) error {
					if int(executions.Load()) != tc.batches {
						return nil
					}
					_, err := pc.CompactIfNeeded(ctx, req)
					return err
				}
			}

			result := backend.Send(t.Context(), req, nil)
			wantRequests, wantSummaries, wantExecutions := tc.batches+1, 0, tc.batches
			if tc.history {
				wantSummaries++
				if !tc.proactive {
					wantRequests++
				}
			}
			if tc.repeat {
				wantRequests++
				wantExecutions++
			}
			if int(requests.Load()) != wantRequests || int(summaries.Load()) != wantSummaries || int(executions.Load()) != wantExecutions {
				t.Errorf("requests/summaries/executions = %d/%d/%d, want %d/%d/%d", requests.Load(), summaries.Load(), executions.Load(), wantRequests, wantSummaries, wantExecutions)
			}
			if !tc.history || tc.again {
				if !chat.IsContextOverflow(result) || !strings.Contains(result.Err.Error(), "context limit") {
					t.Fatalf("expected context limit error, got %v", result.Err)
				}
			} else if result.Err != nil || result.Text != "done" {
				t.Fatalf("send failed: %q, %v", result.Text, result.Err)
			}
			if !tc.history {
				if !strings.Contains(result.Err.Error(), "preserving the current send") {
					t.Error("context limit error did not explain why the send could not be compacted")
				}
				reopened, err := pisession.Open(m.Path())
				if err != nil {
					t.Fatal(err)
				}
				kept := reopened.Project().Messages
				var prompts, results int
				for _, msg := range kept {
					switch msg.Role {
					case pimsg.RoleUser:
						prompts++
						if len(msg.ContentBlocks()) != 2 {
							t.Error("failed send lost a prompt image")
						}
					case pimsg.RoleToolResult:
						results++
					case pimsg.RoleCompactionSummary:
						t.Error("failed send wrote an unsafe checkpoint")
					}
				}
				wantPrompts := 1
				if tc.queued {
					wantPrompts++
				}
				if prompts != wantPrompts || results != tc.batches {
					t.Errorf("failed send retained %d prompts and %d tool results, want %d and %d", prompts, results, wantPrompts, tc.batches)
				}
			}
		})
	}
}
