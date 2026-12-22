package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/pimsg"
	pisession "github.com/iamcheyan/hoshi/internal/session"
	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/terminal"
)

type subagentFakeBackend func(context.Context, chat.Request) chat.Result

func (subagentFakeBackend) SupportsTools() bool { return true }

func (f subagentFakeBackend) Send(ctx context.Context, req chat.Request, _ func(string)) chat.Result {
	return f(ctx, req)
}

func TestSubagentDispatchPermissionAndIsolation(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("inside.txt", []byte("inside marker"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside marker"), 0600); err != nil {
		t.Fatal(err)
	}
	pathArg := func(path string) string {
		raw, _ := json.Marshal(map[string]string{"path": path})
		return string(raw)
	}
	parentRequests, childRequests := 0, 0
	backend := subagentFakeBackend(func(ctx context.Context, req chat.Request) chat.Result {
		if req.Text == "parent task" {
			parentRequests++
			if !requestHasTool(req, "subagent") || !requestHasTool(req, "bash") || requestHasTool(req, "grep") {
				t.Fatalf("parent tools = %v", req.Tools)
			}
			for _, task := range []string{"first child task", "second child task"} {
				out, err := req.ToolRichHandlerWithUpdates(ctx, chat.ToolCall{Name: "subagent", Arguments: fmt.Sprintf(`{"task":%q}`, task)}, nil)
				if err != nil || out.Text != "child summary" || len(out.Images) != 0 {
					t.Fatalf("delegation = %+v, %v", out, err)
				}
			}
			return chat.Result{Text: "parent summary", StopReason: "stop"}
		}
		childRequests++
		if !strings.HasSuffix(req.Text, "child task") || req.Model != "m1" || req.MaxOutput != 700 || req.SerialTools || req.Thinking != chat.ThinkingOff {
			t.Fatalf("child request = %+v", req)
		}
		if strings.Contains(req.System, "private parent system") || len(req.Context)+len(req.History)+len(req.Images)+len(req.ToolTurns) != 0 ||
			req.ProjectContext != nil || req.Steering != nil || req.FollowUp != nil || req.AdditionalTools != nil || req.RestoreTools != nil ||
			req.OnToolCall != nil || req.OnToolUpdate != nil || req.OnToolResult != nil || req.ToolRichHandlerWithUpdates != nil || req.Retry != nil {
			t.Fatal("child inherited parent context or state")
		}
		if len(req.Tools) != 1 || req.Tools[0].Name != "read" {
			t.Fatalf("child tools = %v", req.Tools)
		}
		for _, name := range []string{"write", "edit", "shell", "bash", "subagent", "web_search", "mcp__example", "grep", "read_file"} {
			if _, err := req.ToolHandler(ctx, chat.ToolCall{Name: name, Arguments: `{}`}); err == nil {
				t.Errorf("child accepted %s", name)
			}
		}
		if _, err := req.ToolHandler(ctx, chat.ToolCall{Name: "read", Arguments: pathArg(outside)}); err == nil {
			t.Error("child read outside the parent boundary")
		}
		if out, err := req.ToolHandler(ctx, chat.ToolCall{Name: "read", Arguments: pathArg("inside.txt")}); err != nil || !strings.Contains(out, "inside marker") {
			t.Fatalf("child read = %q, %v", out, err)
		}
		if err := req.OnMessage(pimsg.UserMessage(req.Text, nil, 1)); err != nil {
			t.Fatal(err)
		}
		return chat.Result{Text: "child summary", StopReason: "stop"}
	})
	a := &app{
		cfg: store.Settings{Provider: "openai", Endpoint: "http://127.0.0.1/v1/chat/completions", System: "private parent system", Tools: true, Harness: store.HarnessFull,
			PiDefaultToolsSet: true, PiDefaultTools: []string{"read", "bash", "subagent"}, MaxOutput: 700},
		session: store.Session{ID: "parent", Model: "m1", Turns: []store.Turn{{User: "private parent history", Assistant: "old response"}}},
		backend: backend, out: io.Discard,
	}
	// The child must use the read-only dispatcher even when full dispatch is locked.
	fullToolDispatchMu.Lock()
	defer fullToolDispatchMu.Unlock()
	a.dispatch([]terminal.Part{{Text: "parent task"}})
	if parentRequests != 1 || childRequests != 2 {
		t.Fatalf("requests = %d parent, %d child", parentRequests, childRequests)
	}
	for _, turn := range a.session.Turns {
		if strings.Contains(turn.User, "child task") || strings.Contains(turn.Assistant, "child summary") {
			t.Fatalf("child transcript leaked into the parent turns: %+v", turn)
		}
	}
}

func TestSubagentUnavailableWithoutParentReadTools(t *testing.T) {
	backend := &toolCapableTestBackend{}
	a := &app{cfg: store.Settings{Provider: "bedrock", Tools: true, Harness: store.HarnessFull,
		PiDefaultToolsSet: true, PiDefaultTools: []string{"subagent", "bash"}},
		session: store.Session{ID: "parent", Model: "m1"}, backend: backend, out: io.Discard}
	a.dispatch([]terminal.Part{{Text: "investigate"}})
	if len(backend.requests) != 1 || requestHasTool(backend.requests[0], "subagent") || !requestHasTool(backend.requests[0], "bash") {
		t.Fatalf("unexpected parent tools: %+v", backend.requests)
	}
}

func TestSubagentUsagePersistsOnceOutsideParentContext(t *testing.T) {
	providerErr := errors.New("provider failed after reporting usage")
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"success", nil}, {"failure", providerErr}, {"canceled", context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, err := pisession.Create(t.TempDir(), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := manager.AppendMessage(pimsg.UserMessage("parent task", nil, 1)); err != nil {
				t.Fatal(err)
			}
			parent := pimsg.Message{Role: pimsg.RoleAssistant, Model: "m1", Usage: &pimsg.Usage{Input: 11, Output: 4, TotalTokens: 15}}
			parent.SetContentBlocks([]pimsg.Content{{Type: pimsg.BlockText, Text: "parent reply"}})
			if _, err := manager.AppendMessage(parent); err != nil {
				t.Fatal(err)
			}
			projected := manager.Project().Messages
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			inputPrice, outputPrice, cachePrice := 2.0, 3.0, 1.0
			a := &app{session: store.PiSessionView(manager), cfg: store.Settings{Provider: "openai", Models: map[string]store.ModelInfo{
				"m1": {ID: "m1", InputPerMillion: &inputPrice, OutputPerMillion: &outputPrice, CacheReadPerMillion: &cachePrice},
			}}}
			a.backend = subagentFakeBackend(func(_ context.Context, req chat.Request) chat.Result {
				if err := req.OnMessage(pimsg.UserMessage(req.Text, nil, 1)); err != nil {
					t.Fatal(err)
				}
				for _, round := range []pimsg.Usage{{Input: 40, CacheRead: 50, Output: 6, TotalTokens: 96}, {Input: 10, Output: 4, TotalTokens: 14}} {
					msg := pimsg.Message{Role: pimsg.RoleAssistant, Usage: &round}
					msg.SetContentBlocks([]pimsg.Content{{Type: pimsg.BlockText, Text: "child reasoning"}})
					if err := req.OnMessage(msg); err != nil {
						t.Fatal(err)
					}
				}
				if tc.err == context.Canceled {
					cancel()
				}
				return chat.Result{Text: "child summary", Err: tc.err, Usage: &chat.Usage{
					InputTokens: 100, CacheReadTokens: 50, PromptIncludesCache: true, OutputTokens: 10, TotalTokens: 110,
				}}
			})
			handler := a.subagentHandler(chat.Request{Model: "m1", Provider: "test-provider"}, workspaceTools)
			if _, err := handler(ctx, chat.ToolCall{Name: "subagent", Arguments: `{"task":"inspect"}`}); !errors.Is(err, tc.err) {
				t.Fatalf("tool error = %v, want %v", err, tc.err)
			}
			reopened, err := pisession.OpenReadOnly(manager.Path())
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, entry := range reopened.ActiveBranch() {
				if entry.Type != pisession.TypeUsage {
					continue
				}
				count++
				var record struct {
					Kind, Provider, Model, Note string
					Usage                       pimsg.Usage
				}
				if err := json.Unmarshal(entry.Raw, &record); err != nil {
					t.Fatal(err)
				}
				wantUsage := pimsg.Usage{Input: 50, CacheRead: 50, Output: 10, TotalTokens: 110, Cost: pimsg.Cost{Total: 0.00018}}
				if record.Kind != "subagent" || record.Provider != "test-provider" || record.Model != "m1" || record.Usage != wantUsage || (record.Note == "failed") != (tc.err != nil) {
					t.Fatalf("wrong usage record: %+v", record)
				}
			}
			if count != 1 {
				t.Fatalf("usage entries = %d, want 1", count)
			}
			a.session = store.PiSessionView(reopened)
			if !reflect.DeepEqual(reopened.Project().Messages, projected) || a.piProjectedContextTokens() != 15 || len(a.session.Turns) != 1 || a.session.Turns[0].Usage.TotalTokens != 15 {
				t.Fatal("child usage or messages polluted the parent turn or context")
			}
		})
	}
}

func TestSubagentCostUsesEachRequestsContextTier(t *testing.T) {
	usage := subagentUsage{total: &chat.Usage{InputTokens: 120, OutputTokens: 2}, rounds: []pimsg.Usage{
		{Input: 60, Output: 1}, {Input: 60, Output: 1},
	}}
	price := chat.ModelPrice{
		PriceRates: chat.PriceRates{Input: 1, Output: 2},
		Tiers:      []chat.PriceTier{{Above: 100, PriceRates: chat.PriceRates{Input: 3, Output: 4}}},
	}
	if cost, ok := usage.estimateCost(price); !ok || cost != 0.000124 {
		t.Fatalf("tiered cost = %g, %v", cost, ok)
	}
}

func TestSubagentCancellation(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		t.Run(fmt.Sprintf("timeout=%t", timeout), func(t *testing.T) {
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			wait := time.Minute
			want := context.Canceled
			if timeout {
				wait, want = 10*time.Millisecond, context.DeadlineExceeded
			}
			started := false
			backend := subagentFakeBackend(func(ctx context.Context, _ chat.Request) chat.Result {
				started = true
				if !timeout {
					cancel()
				}
				<-ctx.Done()
				return chat.Result{Text: "late result", StopReason: "stop"}
			})
			out, _, err := runSubagent(parent, backend, chat.Request{}, `{"task":"inspect"}`, wait)
			if !started || !errors.Is(err, want) || out.Text != "" {
				t.Fatalf("cancellation = %+v, %v, started=%t", out, err, started)
			}
		})
	}
}

func TestSubagentArgumentsAndSummaryBudget(t *testing.T) {
	calls := 0
	backend := subagentFakeBackend(func(context.Context, chat.Request) chat.Result {
		calls++
		return chat.Result{Text: strings.Repeat("界", subagentMaxReplyBytes), StopReason: "stop"}
	})
	for _, raw := range []string{`null`, `{"task":null}`, `{"task":"  "}`, `{"task":"read","cwd":"/"}`, `{"task":"read"} {}`, fmt.Sprintf(`{"task":%q}`, strings.Repeat("a", subagentMaxTaskBytes+1))} {
		if _, _, err := runSubagent(t.Context(), backend, chat.Request{}, raw, time.Minute); err == nil {
			t.Fatal("invalid arguments accepted")
		}
	}
	if calls != 0 {
		t.Fatal("invalid arguments reached the backend")
	}
	out, _, err := runSubagent(t.Context(), backend, chat.Request{}, `{"task":"inspect"}`, time.Minute)
	if err != nil || len(out.Text) > subagentMaxReplyBytes || !utf8.ValidString(out.Text) || !strings.HasSuffix(out.Text, "[Subagent summary truncated]") {
		t.Fatalf("summary budget = %d bytes, %v", len(out.Text), err)
	}
}

func TestSubagentBudgetsThroughToolLoop(t *testing.T) {
	for _, tc := range []struct {
		name, want      string
		batch, requests int
	}{
		{"rounds", "model round budget", 1, subagentMaxRounds},
		{"calls", "tool call budget", subagentMaxCalls + 1, 1},
		{"transcript", "transcript output budget", 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := requests.Add(1)
				var input struct {
					MaxTokens int `json:"max_tokens"`
					Messages  []struct {
						Role    string          `json:"role"`
						Content json.RawMessage `json:"content"`
					} `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.MaxTokens != 0 {
					t.Errorf("provider max tokens = %d, %v", input.MaxTokens, err)
				}
				results := 0
				for _, message := range input.Messages {
					if message.Role == "tool" && string(message.Content) == `"file.txt"` {
						results++
					}
				}
				if results != int(n)-1 {
					t.Errorf("round %d included %d previous child tool results", n, results)
				}
				calls := make([]map[string]any, tc.batch)
				for i := range calls {
					calls[i] = map[string]any{"id": fmt.Sprintf("call_%d_%d", n, i), "type": "function", "function": map[string]string{"name": "ls", "arguments": `{}`}}
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"choices": []any{map[string]any{
						"finish_reason": "tool_calls", "message": map[string]any{"role": "assistant", "tool_calls": calls},
					}},
					"usage": map[string]int{"prompt_tokens": 20, "completion_tokens": 5, "total_tokens": 25},
				})
			}))
			defer srv.Close()
			toolCalls := 0
			req := chat.Request{Model: "model", Tools: slices.Clone(workspaceTools[:1]), MaxOutput: 0, SerialTools: true,
				ToolHandler: func(context.Context, chat.ToolCall) (string, error) {
					toolCalls++
					if tc.name == "transcript" {
						return strings.Repeat("x", subagentContextBytes), nil
					}
					return "file.txt", nil
				}}
			_, usage, err := runSubagent(t.Context(), chat.NewOpenAI(srv.URL+"/v1/chat/completions", false), req, `{"task":"inspect"}`, time.Minute)
			if err == nil || !strings.Contains(err.Error(), tc.want) || int(requests.Load()) != tc.requests {
				t.Fatalf("budget = %v, requests = %d", err, requests.Load())
			}
			if usage.total == nil || usage.total.TotalTokens != 25*tc.requests {
				t.Fatalf("billed usage lost on budget error: %+v", usage.total)
			}
			if tc.name == "calls" && toolCalls != 0 {
				t.Fatalf("oversized batch executed %d tools", toolCalls)
			}
		})
	}
}
