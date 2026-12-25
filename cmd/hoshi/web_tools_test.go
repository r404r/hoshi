package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/webchat"
)

func TestWebToolHarnessModesAndWorkDirIsolation(t *testing.T) {
	cfg := store.Settings{MaxOutput: 1024, ReadOutside: true}
	prepare := newWebToolHarness(cfg)

	wsA := t.TempDir()
	wsB := t.TempDir()
	outsideDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(wsA, "a.txt"), []byte("from-A\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsB, "b.txt"), []byte("from-B\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. chat mode returns no tools.
	chatRes := prepare(context.Background(), store.HarnessChat, wsA, "base", nil, "m", "", "", nil)
	if len(chatRes.Tools) != 0 || chatRes.Handler != nil {
		t.Fatalf("chat mode should have no tools, got %d tools", len(chatRes.Tools))
	}

	// 2. readonly mode exposes read-only tools and no write/edit/shell.
	roRes := prepare(context.Background(), store.HarnessReadOnly, wsA, "base", nil, "m", "", "", nil)
	toolNames := map[string]bool{}
	for _, tool := range roRes.Tools {
		toolNames[tool.Name] = true
	}
	for _, want := range []string{"ls", "find", "grep", "read"} {
		if !toolNames[want] {
			t.Fatalf("readonly missing tool %q", want)
		}
	}
	for _, forbid := range []string{"write", "edit", "shell"} {
		if toolNames[forbid] {
			t.Fatalf("readonly must not expose %q", forbid)
		}
	}

	// 3. Concurrent handlers in different workspaces stay completely isolated.
	roB := prepare(context.Background(), store.HarnessReadOnly, wsB, "base", nil, "m", "", "", nil)
	var wg sync.WaitGroup
	var outA, outB string
	var errA, errB error
	wg.Add(2)
	go func() {
		defer wg.Done()
		var out chat.ToolOutput
		out, errA = roRes.Handler(context.Background(), chat.ToolCall{ID: "1", Name: "read", Arguments: `{"path":"a.txt"}`}, nil)
		outA = out.Text
	}()
	go func() {
		defer wg.Done()
		var out chat.ToolOutput
		out, errB = roB.Handler(context.Background(), chat.ToolCall{ID: "2", Name: "read", Arguments: `{"path":"b.txt"}`}, nil)
		outB = out.Text
	}()
	wg.Wait()
	if errA != nil || !strings.Contains(outA, "from-A") {
		t.Fatalf("workspace A read mismatch: err=%v out=%q", errA, outA)
	}
	if errB != nil || !strings.Contains(outB, "from-B") {
		t.Fatalf("workspace B read mismatch: err=%v out=%q", errB, outB)
	}

	// 4. full mode writes inside workspace directly without asking approval,
	//    and asks approval when writing outside workspace.
	var approvals []webchat.ToolApprovalRequest
	allowNext := false
	fullRes := prepare(context.Background(), store.HarnessFull, wsA, "base", nil, "m", "", "", func(ctx context.Context, req webchat.ToolApprovalRequest) error {
		approvals = append(approvals, req)
		if !allowNext {
			return errors.New("denied by user")
		}
		return nil
	})
	// Direct write inside wsA.
	if _, err := fullRes.Handler(context.Background(), chat.ToolCall{
		ID:        "w1",
		Name:      "write",
		Arguments: `{"path":"inside.txt","content":"hello inside\n"}`,
	}, nil); err != nil {
		t.Fatalf("inside write failed: %v", err)
	}
	if len(approvals) != 0 {
		t.Fatalf("inside workspace write should not prompt approval, got %+v", approvals)
	}
	data, err := os.ReadFile(filepath.Join(wsA, "inside.txt"))
	if err != nil || string(data) != "hello inside\n" {
		t.Fatalf("inside.txt content mismatch: %q err=%v", string(data), err)
	}

	// Write outside wsA: first denied, then allowed.
	outsideFile := filepath.Join(outsideDir, "outside.txt")
	argsBytes, _ := json.Marshal(map[string]string{"path": outsideFile, "content": "external\n"})
	if _, err := fullRes.Handler(context.Background(), chat.ToolCall{
		ID:        "w2",
		Name:      "write",
		Arguments: string(argsBytes),
	}, nil); err == nil {
		t.Fatal("denied outside write should return error")
	}
	if len(approvals) != 1 || approvals[0].Reason != "write outside the workspace" {
		t.Fatalf("expected outside workspace approval, got %+v", approvals)
	}
	if _, err := os.Stat(outsideFile); !os.IsNotExist(err) {
		t.Fatalf("denied outside file must not be created")
	}

	allowNext = true
	if _, err := fullRes.Handler(context.Background(), chat.ToolCall{
		ID:        "w3",
		Name:      "write",
		Arguments: string(argsBytes),
	}, nil); err != nil {
		t.Fatalf("allowed outside write failed: %v", err)
	}
	if data, err := os.ReadFile(outsideFile); err != nil || string(data) != "external\n" {
		t.Fatalf("allowed outside file mismatch: %q err=%v", string(data), err)
	}

	// 5. full mode in user Home dir requires approval for shell/write.
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		var homeApprovals []webchat.ToolApprovalRequest
		homeRes := prepare(context.Background(), store.HarnessFull, home, "base", nil, "m", "", "", func(ctx context.Context, req webchat.ToolApprovalRequest) error {
			homeApprovals = append(homeApprovals, req)
			return errors.New("denied")
		})
		if _, err := homeRes.Handler(context.Background(), chat.ToolCall{
			ID:        "s1",
			Name:      "shell",
			Arguments: `{"command":"echo hi"}`,
		}, nil); err == nil {
			t.Fatal("denied home shell command should fail")
		}
		if len(homeApprovals) != 1 || homeApprovals[0].Reason != "shell command in home directory" {
			t.Fatalf("expected home directory shell approval, got %+v", homeApprovals)
		}
	}
}
