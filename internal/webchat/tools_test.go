package webchat

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/store"
)

func initTempGitWorkspace(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pkg", "util.go"), []byte("package pkg\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if gitPath, err := exec.LookPath("git"); err == nil && gitPath != "" {
		run := func(args ...string) {
			cmd := exec.Command(gitPath, args...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=Test",
				"GIT_AUTHOR_EMAIL=test@example.com",
				"GIT_COMMITTER_NAME=Test",
				"GIT_COMMITTER_EMAIL=test@example.com",
			)
			_ = cmd.Run()
		}
		run("init", "-b", "main")
		run("add", "main.go")
		run("commit", "-m", "init")
		_ = os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() { println(\"dirty\") }\n"), 0o600)
	}
	return dir
}

func TestWebChatWorkspaceAPIsAndCSRF(t *testing.T) {
	ws := initTempGitWorkspace(t)
	h := store.Store{Root: t.TempDir(), Enabled: true}
	srv := &Server{
		History: h,
		Model:   "test-model",
		PrepareTools: func(ctx context.Context, mode, workDir, baseSystem string, backend chat.Backend, model, provider, api string, approve func(context.Context, ToolApprovalRequest) error) ToolHarnessResult {
			return ToolHarnessResult{System: baseSystem}
		},
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. /api/workspace/info reports directory, git branch, and dirty flag.
	resp, err := http.Get(ts.URL + "/api/workspace/info?path=" + ws)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("workspace info status = %d", resp.StatusCode)
	}
	var info workspaceInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatal(err)
	}
	if info.Path == "" || info.Name == "" {
		t.Fatalf("unexpected workspace info: %+v", info)
	}
	if _, err := exec.LookPath("git"); err == nil {
		if !info.IsGit || info.Branch != "main" || !info.Dirty {
			t.Fatalf("expected dirty git repo on branch main, got %+v", info)
		}
	}

	// 2. /api/workspace/dirs lists subdirectories.
	respDirs, err := http.Get(ts.URL + "/api/workspace/dirs?path=" + ws)
	if err != nil {
		t.Fatal(err)
	}
	defer respDirs.Body.Close()
	var dirsResp struct {
		Current workspaceInfo `json:"current"`
		Dirs    []struct {
			Name string `json:"name"`
		} `json:"dirs"`
	}
	if err := json.NewDecoder(respDirs.Body).Decode(&dirsResp); err != nil {
		t.Fatal(err)
	}
	foundPkg := false
	for _, e := range dirsResp.Dirs {
		if e.Name == "pkg" {
			foundPkg = true
		}
	}
	if !foundPkg {
		t.Fatalf("expected pkg subdir, got %+v", dirsResp.Dirs)
	}

	// 3. /api/workspace/files matches @ mention queries.
	respFiles, err := http.Get(ts.URL + "/api/workspace/files?path=" + ws + "&q=util")
	if err != nil {
		t.Fatal(err)
	}
	defer respFiles.Body.Close()
	var filesResp struct {
		Files []string `json:"files"`
	}
	if err := json.NewDecoder(respFiles.Body).Decode(&filesResp); err != nil {
		t.Fatal(err)
	}
	if len(filesResp.Files) != 1 || filesResp.Files[0] != "pkg/util.go" {
		t.Fatalf("expected [pkg/util.go], got %+v", filesResp.Files)
	}

	// 4. Cross-site POST is rejected with 403.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/sessions", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	csrfResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	csrfResp.Body.Close()
	if csrfResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site POST, got %d", csrfResp.StatusCode)
	}
}

type mockToolBackend struct {
	run func(ctx context.Context, req chat.Request, onText func(string)) chat.Result
}

func (m *mockToolBackend) Send(ctx context.Context, req chat.Request, onText func(string)) chat.Result {
	return m.run(ctx, req, onText)
}

func TestWebChatToolStreamingAndApproval(t *testing.T) {
	ws := initTempGitWorkspace(t)
	h := store.Store{Root: t.TempDir(), Enabled: true}
	backend := &mockToolBackend{
		run: func(ctx context.Context, req chat.Request, onText func(string)) chat.Result {
			onText("Checking workspace first.")
			call := chat.ToolCall{ID: "call-1", Name: "write", Arguments: `{"path":"/tmp/outside.txt","content":"hi"}`}
			if req.OnToolCall != nil {
				req.OnToolCall(call)
			}
			out, err := req.ToolRichHandlerWithUpdates(ctx, call, func(partial chat.ToolOutput) {
				if req.OnToolUpdate != nil {
					req.OnToolUpdate(call, partial)
				}
			})
			if req.OnToolResult != nil {
				req.OnToolResult(call, 15*time.Millisecond, out, err)
			}
			if err != nil {
				return chat.Result{Err: err}
			}
			onText("Done writing.")
			return chat.Result{Text: "Done writing."}
		},
	}

	srv := &Server{
		Backend: backend,
		History: h,
		Model:   "test-model",
		PrepareTools: func(ctx context.Context, mode, workDir, baseSystem string, b chat.Backend, model, provider, api string, approve func(context.Context, ToolApprovalRequest) error) ToolHarnessResult {
			if mode == "chat" {
				return ToolHarnessResult{System: baseSystem}
			}
			return ToolHarnessResult{
				System: baseSystem,
				Tools:  []chat.ToolDefinition{{Name: "write", Description: "write file"}},
				Handler: func(ctx context.Context, call chat.ToolCall, update func(chat.ToolOutput)) (chat.ToolOutput, error) {
					if err := approve(ctx, ToolApprovalRequest{
						Tool:   call.Name,
						Target: "/tmp/outside.txt",
						Reason: "write outside the workspace",
					}); err != nil {
						return chat.ToolOutput{}, err
					}
					if update != nil {
						update(chat.ToolOutput{Text: "writing..."})
					}
					return chat.ToolOutput{Text: "wrote /tmp/outside.txt"}, nil
				},
			}
		},
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Create session with workspace + full harness.
	createResp, err := http.Post(ts.URL+"/api/sessions", "application/json", strings.NewReader(`{"workspace":`+mustJSON(ws)+`,"harness":"full"}`))
	if err != nil {
		t.Fatal(err)
	}
	var created sessionView
	if err := json.NewDecoder(createResp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	createResp.Body.Close()
	if created.Harness != "full" || created.Workspace == "" {
		t.Fatalf("unexpected created session: %+v", created)
	}

	// Send message and process SSE stream, approving when event: approval arrives.
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("message", "please write file")
	_ = mw.WriteField("harness", "full")
	_ = mw.Close()

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/sessions/"+created.ID+"/messages", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	sseResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(sseResp.Body)
		t.Fatalf("SSE status %d: %s", sseResp.StatusCode, string(raw))
	}

	var seenEvents []string
	scanner := bufio.NewScanner(sseResp.Body)
	var curEvent string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "event: ") {
			curEvent = strings.TrimPrefix(line, "event: ")
			seenEvents = append(seenEvents, curEvent)
		} else if strings.HasPrefix(line, "data: ") {
			data := strings.TrimPrefix(line, "data: ")
			if curEvent == "approval" {
				var ap ToolApprovalRequest
				if err := json.Unmarshal([]byte(data), &ap); err != nil {
					t.Fatal(err)
				}
				approveResp, err := http.Post(
					ts.URL+"/api/sessions/"+created.ID+"/approvals/"+ap.ID,
					"application/json",
					strings.NewReader(`{"allow":true}`),
				)
				if err != nil {
					t.Fatal(err)
				}
				approveResp.Body.Close()
				if approveResp.StatusCode != http.StatusOK {
					t.Fatalf("approval POST status = %d", approveResp.StatusCode)
				}
			}
		}
	}

	joined := strings.Join(seenEvents, ",")
	for _, want := range []string{"delta", "tool_call", "approval", "tool_update", "tool_result", "done"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing SSE event %q in %v", want, seenEvents)
		}
	}

	// Verify persisted session contains interleaved segments and harness.
	getResp, err := http.Get(ts.URL + "/api/sessions/" + created.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer getResp.Body.Close()
	var loaded sessionView
	if err := json.NewDecoder(getResp.Body).Decode(&loaded); err != nil {
		t.Fatal(err)
	}
	if loaded.Harness != "full" || len(loaded.Turns) != 1 {
		t.Fatalf("unexpected persisted session: harness=%q turns=%d", loaded.Harness, len(loaded.Turns))
	}
	if len(loaded.Turns[0].Segments) < 3 {
		t.Fatalf("expected interleaved text/tools/text segments, got %+v", loaded.Turns[0].Segments)
	}
}

func TestWebChatToolsWorkspaceAndApprovalBrowser(t *testing.T) {
	ws := initTempGitWorkspace(t)
	h := store.Store{Root: t.TempDir(), Enabled: true}
	turnNum := 0
	backend := &mockToolBackend{
		run: func(ctx context.Context, req chat.Request, onText func(string)) chat.Result {
			turnNum++
			if turnNum == 1 {
				onText("Inspecting project files…")
				call := chat.ToolCall{ID: "c1", Name: "write", Arguments: `{"path":"/tmp/demo.txt","content":"line 1\nline 2\nline 3\nline 4\nline 5\nline 6\nline 7\n"}`}
				if req.OnToolCall != nil {
					req.OnToolCall(call)
				}
				out, err := req.ToolRichHandlerWithUpdates(ctx, call, func(partial chat.ToolOutput) {
					if req.OnToolUpdate != nil {
						req.OnToolUpdate(call, partial)
					}
				})
				if req.OnToolResult != nil {
					req.OnToolResult(call, 10*time.Millisecond, out, err)
				}
				if err != nil {
					return chat.Result{Err: err}
				}
				onText("Updated successfully.")
				return chat.Result{Text: "Updated successfully."}
			}
			onText("Queued follow-up completed.")
			return chat.Result{Text: "Queued follow-up completed."}
		},
	}
	srv := &Server{
		Backend: backend,
		History: h,
		Model:   "test-model",
		PrepareTools: func(ctx context.Context, mode, workDir, baseSystem string, b chat.Backend, model, provider, api string, approve func(context.Context, ToolApprovalRequest) error) ToolHarnessResult {
			if mode == "chat" {
				return ToolHarnessResult{System: baseSystem}
			}
			return ToolHarnessResult{
				System: baseSystem,
				Tools:  []chat.ToolDefinition{{Name: "write", Description: "write"}},
				Handler: func(ctx context.Context, call chat.ToolCall, update func(chat.ToolOutput)) (chat.ToolOutput, error) {
					if err := approve(ctx, ToolApprovalRequest{
						Tool:   "write",
						Target: "/tmp/demo.txt",
						Reason: "write outside the workspace",
					}); err != nil {
						return chat.ToolOutput{}, err
					}
					return chat.ToolOutput{Text: "wrote /tmp/demo.txt"}, nil
				},
			}
		},
	}

	script := `(async()=>{
 const assert=(ok,label)=>{if(!ok)throw Error(label)};
 await browserWait(()=>toolsAvailable && !$('composerBar').hidden,'composer bar visible');
 assert($('wsPickerLabel').textContent==='~','defaults to home ~');
 assert($('harnessModeBtn').classList.contains('is-readonly'),'defaults to readonly mode');

 // 1. Pick git workspace via popover search path + Enter
 $('wsPickerBtn').click();
 await browserWait(()=>document.getElementById('wsPickerPop')!==null,'workspace picker opens');
 const wsInput=document.querySelector('#wsPickerPop input');
 wsInput.value=` + mustJSON(ws) + `;
 wsInput.dispatchEvent(new Event('input'));
 wsInput.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',bubbles:true,cancelable:true}));
 await browserWait(()=>!document.getElementById('wsPickerPop') && $('wsPickerLabel').textContent!== '~','workspace switched');
 await browserWait(()=>!$('wsDraftBranchPill').hidden && $('wsDraftBranchName').textContent==='main','git branch pill shows main');

 // 2. Shift+Tab toggles readonly -> full
 document.dispatchEvent(new KeyboardEvent('keydown',{key:'Tab',shiftKey:true,bubbles:true,cancelable:true}));
 await browserWait(()=>$('harnessModeBtn').classList.contains('is-full'),'Shift+Tab switched to full');

 // 3. @ file mention autocomplete inserts @main.go
 const msg=$('message');
 msg.focus();
 msg.value='Check @main';
 msg.setSelectionRange(msg.value.length,msg.value.length);
 msg.dispatchEvent(new Event('input'));
 await browserWait(()=>!$('atMenu').hidden && $('atMenu').textContent.includes('main.go'),'@ file autocomplete appears');
 msg.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',bubbles:true,cancelable:true}));
 assert(msg.value.includes('@main.go '),'Enter inserted @main.go');

 // 4. Send message -> live tool card + live bottom status bar + inline approval card
 $('composer').requestSubmit();
 await browserWait(()=>document.querySelector('.tool-card.is-pending')!==null,'live pending tool card appears');
 await browserWait(()=>document.querySelector('.approval-card .approval-btn-allow')!==null,'inline approval card appears');
 assert(document.querySelector('.turn-status.is-approval,.live-status.is-approval')!==null,'live bottom working status bar visible during approval');

 // 5. Queue a follow-up message while turn 1 is still running
 msg.value='Follow-up after write';
 msg.dispatchEvent(new Event('input'));
 assert(!$('queueSendBtn').hidden,'queue button visible while busy with text');
 $('composer').requestSubmit();
 await browserWait(()=>!$('queueStrip').hidden && $('queueStrip').textContent.includes('Follow-up after write'),'follow-up message queued');

 // 6. Approve turn 1 -> smart collapsed peek renders -> queued turn 2 auto-runs -> live status disappears
 document.querySelector('.approval-card .approval-btn-allow').click();
 await browserWait(()=>!busy && $('queueStrip').hidden && $('messageList').textContent.includes('Queued follow-up completed.'),'queued follow-up auto-drained and completed');
 assert(document.querySelector('.turn-status,.live-status')===null,'live bottom status bar disappears when finished');
 const writeCard=document.querySelector('.tool-card[data-tool="write"]');
 assert(writeCard && !writeCard.open && writeCard.querySelector('.tool-card-peek')?.textContent.includes('line 1'),'write tool card shows smart partial peek while collapsed');
 assert(activeSession.harness==='full','session persisted full harness');
 })()`

	runBrowserPage(t, "/page", 1280, 820, webChatBrowserPage(script, srv.Handler()))
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestWebChatSteeringCompactBranchDiffAndSessionScope(t *testing.T) {
	ws := initTempGitWorkspace(t)
	h := store.Store{Root: t.TempDir(), Enabled: true}
	var steeredText string
	var approvalCount int
	var webSearchOn = true

	backend := &mockToolBackend{
		run: func(ctx context.Context, req chat.Request, onText func(string)) chat.Result {
			// Call 1 triggers approval; client resolves with session_dir AND sends steering.
			call1 := chat.ToolCall{ID: "c1", Name: "write", Arguments: `{"path":"/tmp/scope-dir/a.txt","content":"a"}`}
			if req.OnToolCall != nil {
				req.OnToolCall(call1)
			}
			out1, err := req.ToolRichHandlerWithUpdates(ctx, call1, nil)
			if req.OnToolResult != nil {
				req.OnToolResult(call1, 5*time.Millisecond, out1, err)
			}
			if err != nil {
				return chat.Result{Err: err}
			}
			// Check mid-run steering right after tool batch!
			if req.Steering != nil {
				if prompts := req.Steering(); len(prompts) > 0 {
					steeredText = prompts[0].Text
				}
			}
			// Call 2 in the SAME directory must pass automatically without another approval!
			call2 := chat.ToolCall{ID: "c2", Name: "write", Arguments: `{"path":"/tmp/scope-dir/b.txt","content":"b"}`}
			if req.OnToolCall != nil {
				req.OnToolCall(call2)
			}
			out2, err := req.ToolRichHandlerWithUpdates(ctx, call2, nil)
			if req.OnToolResult != nil {
				req.OnToolResult(call2, 5*time.Millisecond, out2, err)
			}
			if err != nil {
				return chat.Result{Err: err}
			}
			onText("All done with steering.")
			return chat.Result{Text: "All done with steering."}
		},
	}

	srv := &Server{
		Backend: backend,
		History: h,
		Model:   "test-model",
		ListSkills: func(workDir string) []SkillInfo {
			return []SkillInfo{{Name: "review", Description: "Code review helper"}}
		},
		ExpandSkill: func(workDir, text string) (string, bool, error) {
			if strings.HasPrefix(text, "/skill:review") {
				return "<skill name=\"review\">Review carefully</skill>\n\n" + strings.TrimPrefix(text, "/skill:review"), true, nil
			}
			return "", false, nil
		},
		ToolsStatus: func(ctx context.Context, workDir string) ToolsStatusView {
			return ToolsStatusView{
				WebSearchConfigured: true,
				WebSearchEnabled:    webSearchOn,
				MCPServers:          []MCPServerStatus{{Name: "docs", ToolCount: 3, Enabled: true}},
			}
		},
		UpdateToolsConfig: func(upd ToolsConfigUpdate) error {
			if upd.WebSearchEnabled != nil {
				webSearchOn = *upd.WebSearchEnabled
			}
			return nil
		},
		PrepareTools: func(ctx context.Context, mode, workDir, baseSystem string, b chat.Backend, model, provider, api string, approve func(context.Context, ToolApprovalRequest) error) ToolHarnessResult {
			if mode == "chat" {
				return ToolHarnessResult{System: baseSystem}
			}
			return ToolHarnessResult{
				System: baseSystem,
				Tools:  []chat.ToolDefinition{{Name: "write", Description: "write"}},
				Handler: func(ctx context.Context, call chat.ToolCall, update func(chat.ToolOutput)) (chat.ToolOutput, error) {
					var args struct{ Path string }
					_ = json.Unmarshal([]byte(call.Arguments), &args)
					if err := approve(ctx, ToolApprovalRequest{
						Tool:              "write",
						Target:            args.Path,
						Reason:            "write outside the workspace",
						ScopeDir:          filepath.Dir(args.Path),
						CanSessionApprove: true,
					}); err != nil {
						return chat.ToolOutput{}, err
					}
					return chat.ToolOutput{Text: "wrote " + args.Path}, nil
				},
			}
		},
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Skills & Tools Status/Config APIs
	skResp, err := http.Get(ts.URL + "/api/workspace/skills?path=" + ws)
	if err != nil {
		t.Fatal(err)
	}
	var skData struct{ Skills []SkillInfo }
	_ = json.NewDecoder(skResp.Body).Decode(&skData)
	skResp.Body.Close()
	if len(skData.Skills) != 1 || skData.Skills[0].Name != "review" {
		t.Fatalf("unexpected skills: %+v", skData.Skills)
	}

	patchReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/tools/config", strings.NewReader(`{"web_search_enabled":false}`))
	patchReq.Header.Set("Content-Type", "application/json")
	patchResp, err := http.DefaultClient.Do(patchReq)
	if err != nil {
		t.Fatal(err)
	}
	var toolsSt ToolsStatusView
	_ = json.NewDecoder(patchResp.Body).Decode(&toolsSt)
	patchResp.Body.Close()
	if toolsSt.WebSearchEnabled || len(toolsSt.MCPServers) != 1 {
		t.Fatalf("unexpected tools status after toggle: %+v", toolsSt)
	}

	// 2. Git Diff & Revert APIs
	if _, err := exec.LookPath("git"); err == nil {
		diffResp, err := http.Get(ts.URL + "/api/workspace/diff?path=" + ws)
		if err != nil {
			t.Fatal(err)
		}
		var diffView WorkspaceDiffView
		_ = json.NewDecoder(diffResp.Body).Decode(&diffView)
		diffResp.Body.Close()
		if !diffView.IsGit || len(diffView.Files) < 1 {
			t.Fatalf("expected dirty git diff files, got %+v", diffView)
		}
		revResp, err := http.Post(ts.URL+"/api/workspace/revert", "application/json", strings.NewReader(`{"path":`+mustJSON(ws)+`,"file":"main.go"}`))
		if err != nil {
			t.Fatal(err)
		}
		revResp.Body.Close()
		if revResp.StatusCode != http.StatusOK {
			t.Fatalf("revert status = %d", revResp.StatusCode)
		}
	}

	// 3. Create session, send /skill:review message, approve with session_dir AND steer mid-run!
	cResp, err := http.Post(ts.URL+"/api/sessions", "application/json", strings.NewReader(`{"workspace":`+mustJSON(ws)+`,"harness":"full"}`))
	if err != nil {
		t.Fatal(err)
	}
	var created sessionView
	_ = json.NewDecoder(cResp.Body).Decode(&created)
	cResp.Body.Close()

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("message", "/skill:review check main.go")
	_ = mw.WriteField("harness", "full")
	_ = mw.Close()

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/sessions/"+created.ID+"/messages", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	sseResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()

	var seenSteeringEvent bool
	scanner := bufio.NewScanner(sseResp.Body)
	var curEvent string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "event: ") {
			curEvent = strings.TrimPrefix(line, "event: ")
			if curEvent == "steering" {
				seenSteeringEvent = true
			}
		} else if strings.HasPrefix(line, "data: ") && curEvent == "approval" {
			approvalCount++
			var ap ToolApprovalRequest
			_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ap)
			// Queue mid-run steering BEFORE releasing approval!
			stResp, err := http.Post(ts.URL+"/api/sessions/"+created.ID+"/steer", "application/json", strings.NewReader(`{"text":"keep it brief"}`))
			if err != nil || stResp.StatusCode != http.StatusOK {
				t.Fatalf("steer failed: err=%v resp=%v", err, stResp)
			}
			stResp.Body.Close()
			// Approve with session_dir scope!
			apResp, err := http.Post(ts.URL+"/api/sessions/"+created.ID+"/approvals/"+ap.ID, "application/json", strings.NewReader(`{"allow":true,"scope":"session_dir"}`))
			if err != nil || apResp.StatusCode != http.StatusOK {
				t.Fatalf("approval failed: err=%v resp=%v", err, apResp)
			}
			apResp.Body.Close()
		}
	}
	if approvalCount != 1 {
		t.Fatalf("expected exactly 1 approval due to session_dir scope, got %d", approvalCount)
	}
	if steeredText != "keep it brief" || !seenSteeringEvent {
		t.Fatalf("expected mid-run steering 'keep it brief' and SSE event, got text=%q event=%v", steeredText, seenSteeringEvent)
	}

	// 4. Branch from turn 0 & compact endpoint
	brResp, err := http.Post(ts.URL+"/api/sessions/"+created.ID+"/branch", "application/json", strings.NewReader(`{"turn":0}`))
	if err != nil {
		t.Fatal(err)
	}
	var branched sessionView
	_ = json.NewDecoder(brResp.Body).Decode(&branched)
	brResp.Body.Close()
	if branched.ID == "" || branched.ID == created.ID || branched.Harness != "full" {
		t.Fatalf("unexpected branched session: %+v", branched)
	}

	cpResp, err := http.Post(ts.URL+"/api/sessions/"+created.ID+"/compact", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	cpResp.Body.Close()
	if cpResp.StatusCode != http.StatusOK {
		t.Fatalf("compact status = %d", cpResp.StatusCode)
	}
}

func TestWebChatAdvancedAgentUXBrowser(t *testing.T) {
	ws := initTempGitWorkspace(t)
	h := store.Store{Root: t.TempDir(), Enabled: true}
	var steered bool
	backend := &mockToolBackend{
		run: func(ctx context.Context, req chat.Request, onText func(string)) chat.Result {
			// Emit 3 consecutive read-only calls to verify bundling + 1 write with approval
			for idx, name := range []string{"read", "grep", "ls"} {
				c := chat.ToolCall{ID: "ro-" + string(rune('1'+idx)), Name: name, Arguments: `{"path":"main.go","pattern":"main"}`}
				if req.OnToolCall != nil {
					req.OnToolCall(c)
				}
				if req.OnToolResult != nil {
					req.OnToolResult(c, 4*time.Millisecond, chat.ToolOutput{Text: "ok"}, nil)
				}
			}
			wCall := chat.ToolCall{ID: "w1", Name: "write", Arguments: `{"path":"/tmp/b-dir/out.txt","content":"hello\n"}`}
			if req.OnToolCall != nil {
				req.OnToolCall(wCall)
			}
			out, err := req.ToolRichHandlerWithUpdates(ctx, wCall, nil)
			if req.OnToolResult != nil {
				req.OnToolResult(wCall, 5*time.Millisecond, out, err)
			}
			if req.Steering != nil {
				if ps := req.Steering(); len(ps) > 0 {
					steered = true
				}
			}
			onText("Finished with bundle and steering.")
			return chat.Result{
				Text:  "Finished with bundle and steering.",
				Usage: &chat.Usage{InputTokens: 10000, OutputTokens: 500, TotalTokens: 10500},
			}
		},
	}
	srv := &Server{
		Backend: backend,
		History: h,
		Model:   "test-model",
		ListCatalog: func(ctx context.Context) ([]ModelEntry, error) {
			return []ModelEntry{{Key: "local/test-model", ID: "test-model", Name: "Test", Provider: "local", ContextWindow: 100000, MaxTokens: 4096, Current: true}}, nil
		},
		ListSkills: func(workDir string) []SkillInfo {
			return []SkillInfo{{Name: "review", Description: "Review code changes"}}
		},
		ToolsStatus: func(ctx context.Context, workDir string) ToolsStatusView {
			return ToolsStatusView{
				WebSearchConfigured: true,
				WebSearchEnabled:    true,
				MCPServers:          []MCPServerStatus{{Name: "github", ToolCount: 4, Enabled: true}},
			}
		},
		UpdateToolsConfig: func(upd ToolsConfigUpdate) error { return nil },
		PrepareTools: func(ctx context.Context, mode, workDir, baseSystem string, b chat.Backend, model, provider, api string, approve func(context.Context, ToolApprovalRequest) error) ToolHarnessResult {
			return ToolHarnessResult{
				System: baseSystem,
				Tools:  []chat.ToolDefinition{{Name: "write", Description: "write"}},
				Handler: func(ctx context.Context, call chat.ToolCall, update func(chat.ToolOutput)) (chat.ToolOutput, error) {
					if err := approve(ctx, ToolApprovalRequest{
						Tool:              "write",
						Target:            "/tmp/b-dir/out.txt",
						Reason:            "write outside the workspace",
						ScopeDir:          "/tmp/b-dir",
						CanSessionApprove: true,
					}); err != nil {
						return chat.ToolOutput{}, err
					}
					return chat.ToolOutput{Text: "wrote"}, nil
				},
			}
		},
	}

	script := `(async()=>{
 const assert=(ok,label)=>{if(!ok)throw Error(label)};
 await browserWait(()=>toolsAvailable && catalogModels.length===1,'ready');

 // 1. Pick git workspace
 draftWorkspace=` + mustJSON(ws) + `;
 draftHarness='full';
 paintComposerBar();

 // 2. Slash menu lists /compact and local /skill:review
 const msg=$('message');
 msg.focus();
 msg.value='/rev';
 msg.dispatchEvent(new Event('input'));
 await browserWait(()=>!$('slashMenu').hidden && $('slashMenu').textContent.includes('/skill:review'),'slash menu lists local skill');
 msg.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',bubbles:true,cancelable:true}));
 assert(msg.value.startsWith('/skill:review '),'Enter selected /skill:review');

 // 3. Submit turn -> wait for session-scope approval button -> steer mid-run -> approve dir!
 $('composer').requestSubmit();
 await browserWait(()=>document.querySelector('.approval-btn-scope')!==null,'session-scope approval button renders');
 msg.value='focus on tests';
 msg.dispatchEvent(new Event('input'));
 assert(!$('steerSendBtn').hidden,'steer button visible while busy');
 $('steerSendBtn').click();
 await browserWait(()=>msg.value==='','steering sent and cleared input');
 document.querySelector('.approval-btn-scope').click();
 await browserWait(()=>!busy && $('messageList').textContent.includes('Finished with bundle and steering.'),'turn completes');

 // 4. Verify 3 consecutive read-only tools bundled cleanly into .tool-bundle
 assert(document.querySelector('.tool-bundle')!==null,'3 consecutive read-only tools auto-bundled');

 // 5. Verify Git changes badge + Diff drawer
 await browserWait(()=>!$('wsChangesBtn').hidden,'git changes pill visible');
 $('wsChangesBtn').click();
 await browserWait(()=>!$('diffDrawer').hidden && $('diffDrawerBody').textContent.includes('main.go'),'diff drawer lists main.go');
 $('diffCloseBtn').click();

 // 6. Verify clickable context badge -> #ctxPop -> manual compact
 await browserWait(()=>!$('contextBadge').hidden,'context badge visible');
 $('contextBadge').click();
 await browserWait(()=>!$('ctxPop').hidden && $('ctxCompactBtn')!==null,'context popover opens');
 $('ctxCompactBtn').click();
 await browserWait(()=>$('ctxPop').hidden,'compact closed popover');

 // 7. Verify MCP / web_search runtime toggles appear in chat options popover
 $('chatOptsBtn').click();
 await browserWait(()=>!$('toolsRuntimeSec').hidden && $('toolsRuntimeSec').textContent.includes('github'),'MCP server toggle rendered');
 $('chatOptsBtn').click();

 // 8. Verify per-turn Branch button creates and opens a new session
 const origId=current;
 document.querySelector('.turn-branch-btn').click();
 await browserWait(()=>current && current!==origId,'branched into new session');
 })()`

	runBrowserPage(t, "/page", 1280, 820, webChatBrowserPage(script, srv.Handler()))
	if !steered {
		t.Fatal("expected backend to receive mid-run steering from browser")
	}
}
