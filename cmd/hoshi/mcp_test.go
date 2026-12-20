package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type echoArgs struct {
	Value string `json:"value"`
}

func testMCPServer() *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "echo"}, func(ctx context.Context, req *mcp.CallToolRequest, args echoArgs) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: args.Value}}}, nil, nil
	})
	return s
}
func TestMCPHelper(t *testing.T) {
	if os.Getenv("HOSHI_MCP_TEST_HELPER") != "1" {
		return
	}
	if err := testMCPServer().Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}
func TestMCPTransports(t *testing.T) {
	server := testMCPServer()
	httpServer := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil))
	defer httpServer.Close()
	for name, cfg := range map[string]any{"stdio": map[string]any{"command": os.Args[0], "args": []string{"-test.run=^TestMCPHelper$"}, "env": map[string]string{"HOSHI_MCP_TEST_HELPER": "1"}}, "http": map[string]any{"url": httpServer.URL}} {
		t.Run(name, func(t *testing.T) {
			data, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"test": cfg}})
			path := filepath.Join(t.TempDir(), "mcp.json")
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			var problems []error
			m := loadMCP(context.Background(), path, t.TempDir(), func(e error) { problems = append(problems, e) })
			defer m.Close()
			if len(problems) > 0 || len(m.definitions) != 3 {
				t.Fatalf("problems=%v definitions=%v", problems, m.definitions)
			}
			out, err := m.call(context.Background(), chat.ToolCall{Name: "mcp__test__echo", Arguments: `{"value":"hello"}`})
			if err != nil || !strings.Contains(out.Text, "hello") {
				t.Fatalf("output=%s err=%v", out.Text, err)
			}
		})
	}
}
func TestMCPRejectsUnsupportedAndCollisions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	data := `{"mcpServers":{"a-b":{"enabled":false},"a_b":{"command":"never"},"bad":{"command":"never","toolExposure":{}},"sse":{"type":"sse","url":"http://localhost"}}}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	var problems []error
	m := loadMCP(context.Background(), path, t.TempDir(), func(e error) { problems = append(problems, e) })
	defer m.Close()
	if len(problems) != 3 || len(m.definitions) != 0 {
		t.Fatal(fmt.Sprint(problems))
	}
}

func TestMCPResourceAndError(t *testing.T) {
	s := mcp.NewServer(&mcp.Implementation{Name: "resource", Version: "1"}, nil)
	s.AddResource(&mcp.Resource{URI: "test://one", Name: "one", MIMEType: "text/plain"}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: "test://one", Text: "resource body"}}}, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "fail"}, func(context.Context, *mcp.CallToolRequest, echoArgs) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "denied"}}}, nil, nil
	})
	server := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "mcp.json")
	b, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"test": map[string]any{"url": server.URL}}})
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	var problems []error
	m := loadMCP(context.Background(), path, t.TempDir(), func(e error) { problems = append(problems, e) })
	defer m.Close()
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	for _, tc := range []struct{ name, args, want string }{{"list_mcp_resources", `{}`, "test://one"}, {"read_mcp_resource", `{"server":"test","uri":"test://one"}`, "resource body"}, {"list_mcp_resource_templates", `{}`, "resourceTemplates"}} {
		out, err := m.call(context.Background(), chat.ToolCall{Name: tc.name, Arguments: tc.args})
		if err != nil || !strings.Contains(out.Text, tc.want) {
			t.Fatalf("%s: %s %v", tc.name, out.Text, err)
		}
	}
	result, err := m.callMCPResult(context.Background(), chat.ToolCall{Name: "mcp__test__fail", Arguments: `{"value":"x"}`})
	if err != nil || !result.IsError || len(result.Content) != 1 {
		t.Fatalf("raw result=%+v err=%v", result, err)
	}
	out, err := m.call(context.Background(), chat.ToolCall{Name: "mcp__test__fail", Arguments: `{"value":"x"}`})
	if err == nil || !out.StructuredError || !strings.Contains(out.Text, "denied") {
		t.Fatalf("%+v %v", out, err)
	}
}
func TestMCPGlobalCollision(t *testing.T) {
	makeServer := func(tool string) *httptest.Server {
		s := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
		mcp.AddTool(s, &mcp.Tool{Name: tool}, func(context.Context, *mcp.CallToolRequest, echoArgs) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: tool}}}, nil, nil
		})
		return httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil))
	}
	a := makeServer("b__c")
	defer a.Close()
	b := makeServer("c")
	defer b.Close()
	data, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"a": map[string]any{"url": a.URL}, "a__b": map[string]any{"url": b.URL}}})
	path := filepath.Join(t.TempDir(), "mcp.json")
	_ = os.WriteFile(path, data, 0600)
	var problems []error
	m := loadMCP(context.Background(), path, t.TempDir(), func(e error) { problems = append(problems, e) })
	defer m.Close()
	if len(problems) != 0 || len(m.tools) != 2 || len(m.sessions) != 2 {
		t.Fatalf("%v %d %d", problems, len(m.tools), len(m.sessions))
	}
	for name, tool := range m.tools {
		out, err := m.call(context.Background(), chat.ToolCall{Name: name, Arguments: `{"value":"x"}`})
		if err != nil || !strings.Contains(out.Text, tool.name) {
			t.Fatalf("%s: %s %v", name, out.Text, err)
		}
	}
	m2 := loadMCP(context.Background(), path, t.TempDir(), func(e error) { t.Error(e) })
	defer m2.Close()
	for name := range m.tools {
		if _, ok := m2.tools[name]; !ok {
			t.Fatalf("unstable name %s", name)
		}
	}
}
func TestMCPCancelConnect(t *testing.T) {
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-done:
		}
	}))
	defer server.Close()
	defer close(done)
	path := filepath.Join(t.TempDir(), "mcp.json")
	data, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"test": map[string]any{"url": server.URL}}})
	_ = os.WriteFile(path, data, 0600)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	m := loadMCP(ctx, path, t.TempDir(), func(error) {})
	defer m.Close()
	if time.Since(start) > 2*time.Second {
		t.Fatal("connection cancellation did not stop promptly")
	}
}
func TestMCPPiConfigAndEnvironment(t *testing.T) {
	piDir, userDir, project := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", piDir)
	t.Setenv("HOSHI_TRUST_PROJECT_MCP", "")
	if err := os.WriteFile(filepath.Join(piDir, "mcp.json"), []byte(`{"mcpServers":{"shared-server":{"command":"pi"},"pi-only":{"command":"pi"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	user := filepath.Join(userDir, "mcp.json")
	if err := os.WriteFile(user, []byte(`{"mcpServers":{"shared_server":{"command":"hoshi"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := readMCPConfig(user, project, func(e error) { t.Fatal(e) })
	var c mcpServerConfig
	if err := json.Unmarshal(cfg.Servers["shared_server"], &c); err != nil || c.Command != "hoshi" || len(cfg.Servers) != 2 {
		t.Fatalf("%+v %v %v", c, cfg.Servers, err)
	}
	t.Setenv("MCP_EXPANSION_TEST", "expanded")
	env := mcpEnvironment([]string{"KEY=old", "OTHER=keep"}, map[string]string{"KEY": "${MCP_EXPANSION_TEST}"})
	joined := strings.Join(env, "|")
	if strings.Count(joined, "KEY=") != 1 || !strings.Contains(joined, "KEY=expanded") || !strings.Contains(joined, "OTHER=keep") {
		t.Fatal(env)
	}
}

func TestMCPProjectTrustAndExposure(t *testing.T) {
	server := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return testMCPServer() }, nil))
	defer server.Close()
	userDir, project := t.TempDir(), t.TempDir()
	user := filepath.Join(userDir, "mcp.json")
	data, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"test-server": map[string]any{"url": server.URL, "headers": map[string]string{"X-Test": "kept"}}}})
	if err := os.WriteFile(user, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(project, ".pi"), 0700); err != nil {
		t.Fatal(err)
	}
	projectPath := filepath.Join(project, ".pi", "mcp.json")
	if err := os.WriteFile(projectPath, []byte(`{"mcpServers":{"test_server":{"exposure":"hidden","toolExposure":{"e*":"hidden","echo":"direct","*":"direct"}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOSHI_TRUST_PROJECT_MCP", "")
	cfg := readMCPConfig(user, project, func(e error) { t.Fatal(e) })
	if _, ok := cfg.Servers["test-server"]; !ok {
		t.Fatal("untrusted override applied")
	}
	t.Setenv("HOSHI_TRUST_PROJECT_MCP", "1")
	cfg = readMCPConfig(user, project, func(e error) { t.Fatal(e) })
	var merged mcpServerConfig
	if err := json.Unmarshal(cfg.Servers["test_server"], &merged); err != nil || merged.URL != server.URL || merged.Headers["X-Test"] != "kept" {
		t.Fatalf("merge: %+v %v", merged, err)
	}
	if got := merged.ToolExposure.effective("echo", merged.Exposure); got != "direct" {
		t.Fatal(got)
	}
	if got := merged.ToolExposure.effective("example", merged.Exposure); got != "hidden" {
		t.Fatal(got)
	}
	var problems []error
	m := loadMCP(context.Background(), user, project, func(e error) { problems = append(problems, e) })
	if len(problems) != 0 || len(m.definitions) != 3 {
		m.Close()
		t.Fatalf("%v %+v", problems, m.definitions)
	}
	if _, err := m.call(context.Background(), chat.ToolCall{Name: "mcp__test_server__echo", Arguments: `{"value":"ok"}`}); err != nil {
		t.Fatal(err)
	}
	m.Close()
	if err := os.WriteFile(projectPath, []byte(`{"mcpServers":{"test-server":{"toolExposure":{"echo":"hidden"}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	m = loadMCP(context.Background(), user, project, func(e error) { t.Error(e) })
	defer m.Close()
	if len(m.definitions) != 0 {
		t.Fatalf("hidden tool declared: %+v", m.definitions)
	}
	if _, err := m.call(context.Background(), chat.ToolCall{Name: "mcp__test_server__echo", Arguments: `{}`}); err == nil {
		t.Fatal("hidden tool callable")
	}
}

func TestMCPProjectReplacementAndInvalidOverrides(t *testing.T) {
	user, project := filepath.Join(t.TempDir(), "mcp.json"), t.TempDir()
	if err := os.WriteFile(user, []byte(`{"mcpServers":{"one":{"command":"user","env":{"SECRET":"kept"}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(project, ".pi"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(project, ".pi", "mcp.json")
	t.Setenv("HOSHI_TRUST_PROJECT_MCP", "1")
	if err := os.WriteFile(path, []byte(`{"mcpServers":{"one":{"command":"project"},"missing":{"enabled":false},"bad":{"url":"http://localhost","auth":{"provider":"x"}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	var problems []error
	cfg := readMCPConfig(user, project, func(e error) { problems = append(problems, e) })
	var c mcpServerConfig
	if err := json.Unmarshal(cfg.Servers["one"], &c); err != nil || c.Command != "project" || len(c.Env) != 0 || len(problems) != 2 || len(cfg.Servers) != 1 {
		t.Fatalf("%+v %v %v", c, problems, err)
	}
}

func TestMCPCLIManagement(t *testing.T) {
	testMCPConfigDir(t)
	var out, errs bytes.Buffer
	for _, args := range [][]string{{"add", "example", "--", "server", "arg"}, {"disable", "example"}, {"enable", "example"}, {"remove", "example"}} {
		if code := runMCP(args, &out, &errs); code != 0 {
			t.Fatalf("%v: %s", args, errs.String())
		}
	}
	path, _ := mcpConfigPath()
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), `"mcpServers": {}`) {
		t.Fatalf("%s %v", data, err)
	}
}

func TestMCPEnvironmentOmitsTabControl(t *testing.T) {
	t.Setenv("HOSHI_TAB_TOKEN", "private")
	t.Setenv("MCP_EXAMPLE", "hello")
	env := mcpEnvironment([]string{"HOSHI_TAB_ENDPOINT=private", "PATH=/bin", "NORMAL=keep"}, map[string]string{
		"HOSHI_TAB_TOKEN": "override", "COPY": "${HOSHI_TAB_TOKEN}", "PUBLIC": "$MCP_EXAMPLE",
	})
	joined := strings.Join(env, "|")
	if strings.Contains(joined, "HOSHI_TAB_") || strings.Contains(joined, "private") || !strings.Contains(joined, "PUBLIC=hello") || !strings.Contains(joined, "NORMAL=keep") || len(env) != 4 {
		t.Error("MCP retained tab settings or lost normal variables")
	}
}
