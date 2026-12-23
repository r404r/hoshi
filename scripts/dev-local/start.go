package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
)

var expectedSHA string // Supplied by the build after hashing hoshi.exe.

func must(e error) {
	if e != nil {
		panic(e)
	}
}
func main() {
	if e := run(); e != nil {
		fmt.Println(e)
		os.Exit(1)
	}
}
func run() error {
	self, e := os.Executable()
	must(e)
	bin := filepath.Join(filepath.Dir(self), "hoshi")
	if runtime.GOOS == "windows" {
		bin += ".exe"
		b, e := os.ReadFile(bin)
		must(e)
		if fmt.Sprintf("%x", sha256.Sum256(b)) != expectedSHA {
			return fmt.Errorf("R7 binary hash mismatch")
		}
	}
	root, e := os.MkdirTemp("", "Hoshi-R7-")
	must(e)
	defer func() {
		if os.RemoveAll(root) != nil {
			fmt.Println("Temporary directory remains:", root)
		}
	}()
	p := func(s string) string { v := filepath.Join(root, s); must(os.MkdirAll(v, 0700)); return v }
	ln, e := net.Listen("tcp4", "127.0.0.1:0")
	must(e)
	defer ln.Close()
	var n atomic.Int32
	srv := &http.Server{ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/chat/completions" || r.Host != ln.Addr().String() || r.Header.Get("Origin") != "" {
			http.NotFound(w, r)
			return
		}
		var q struct {
			Messages []struct {
				Role    string
				Content any
			}
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&q) != nil {
			w.WriteHeader(400)
			return
		}
		s := ""
		for _, m := range q.Messages {
			if m.Role == "user" {
				s, _ = m.Content.(string)
				if a, ok := m.Content.([]any); ok {
					for _, v := range a {
						if o, ok := v.(map[string]any); ok {
							t, _ := o["text"].(string)
							s += t
						}
					}
				}
			}
		}
		s = strings.TrimSpace(s)
		id := n.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		say := func(t string) {
			b, _ := json.Marshal(t)
			fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%s}}]}\n\n", b)
			w.(http.Flusher).Flush()
		}
		label := "other"
		switch s {
		case "DraftA\nB":
			label = "PASS: DraftA + LF + B"
		case "A\nB":
			label = "A + LF + B"
		case "Draft":
			label = "EARLY: Draft"
		case "AB", "B", "WAIT", "OK":
			label = s
		}
		say(fmt.Sprintf("R7 #%d | %s", id, label))
		if s == "WAIT" {
			say(" | 20s ...")
			select {
			case <-r.Context().Done():
				return
			case <-time.After(20 * time.Second):
				say(" done")
			}
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	})}
	go srv.Serve(ln)
	defer srv.Close()
	url := "http://" + ln.Addr().String() + "/v1/chat/completions"
	cfg := filepath.Join(p("config/hoshi"), "config.toml")
	must(os.WriteFile(cfg, []byte(fmt.Sprintf(`[chat]
provider="openai"
harness="chat"
tools=false
[openai]
endpoint=%q
model_id="r7-local"
stream=true
[ui]
language="zh"
fullscreen=true
vim_mode=true
`, url)), 0600))
	cmd := exec.Command(bin, "--config", cfg, "--session-dir", p("sessions"), "--harness", "chat", "--provider", "openai", "--model", "r7-local", "--endpoint", url)
	cmd.Dir = p("work")
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	for _, k := range []string{"SystemRoot", "WINDIR", "WT_SESSION", "TERM", "COLORTERM", "TERM_PROGRAM", "TERM_PROGRAM_VERSION", "LANG", "PATHEXT"} {
		if v := os.Getenv(k); v != "" {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	path := "/usr/bin:/bin"
	if runtime.GOOS == "windows" {
		path = filepath.Join(os.Getenv("SystemRoot"), "System32")
	}
	cmd.Env = append(cmd.Env, "PATH="+path, "GIT_CONFIG_NOSYSTEM=1", "OPENAI_API_KEY=r7-local-dummy", "HOME="+p("home"), "USERPROFILE="+p("home"), "APPDATA="+p("app"), "LOCALAPPDATA="+p("local"), "XDG_CONFIG_HOME="+p("config"), "XDG_CACHE_HOME="+p("cache"), "XDG_STATE_HOME="+p("state"), "XDG_DATA_HOME="+p("data"), "PI_CODING_AGENT_DIR="+p("pi"), "TEMP="+p("tmp"), "TMP="+p("tmp"), "TMPDIR="+p("tmp"))
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt)
	defer signal.Stop(ch)
	fmt.Println("R7 | local fixture | temporary session | WAIT = 20s")
	e = cmd.Run()
	fmt.Println("R7 local requests:", n.Load())
	return e
}
