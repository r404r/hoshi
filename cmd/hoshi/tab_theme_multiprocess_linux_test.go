//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cvt "charm.land/cvt"
	"github.com/charmbracelet/x/ansi"
)

func hasFooterTheme(screen, name string) bool {
	pane := strings.TrimSuffix(screen, "\n")
	last := pane[strings.LastIndexByte(pane, '\n')+1:]
	return strings.Contains(ansi.Strip(last), "theme:"+name+"  ")
}

// This exercises independent host and child processes, rather than sharing the
// process-wide palette between a simulated child and host.
func TestTabThemeAcrossProcesses(t *testing.T) {
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux unavailable")
	}
	started := make(chan string, 4)
	release := make(chan struct{})
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"data":[]}`)
			return
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		var request struct {
			Messages []struct{ Content json.RawMessage }
		}
		_ = json.Unmarshal(body, &request)
		answer := "PALETTE-ANSWER"
		if n := len(request.Messages); n == 0 || string(request.Messages[n-1].Content) != `"palette-probe"` {
			started <- string(body)
			<-release
			answer = "done"
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":"fixture","object":"chat.completion","model":"fixture","choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, answer)
	}))
	defer fixture.Close()
	defer close(release)
	dir := t.TempDir()
	workspace := filepath.Join(dir, "workspace")
	if err := os.Mkdir(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.name", "Test"}, {"config", "user.email", "test@example.com"}, {"commit", "--allow-empty", "-qm", "initial"}} {
		if out, err := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null", "-C", workspace}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	binary := filepath.Join(dir, "hoshi")
	buildArgs := []string{"build"}
	if os.Getenv("HOSHI_TEST_RACE") == "1" {
		buildArgs = append(buildArgs, "-race")
	}
	buildArgs = append(buildArgs, "-o", binary, ".")
	if out, err := exec.Command("go", buildArgs...).CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	home := filepath.Join(dir, "home")
	config := filepath.Join(home, ".config", "hoshi")
	if err := os.MkdirAll(config, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "config.toml"), []byte(fmt.Sprintf("[chat]\nprovider=\"openai\"\n[openai]\nendpoint=\"%s/v1/chat/completions\"\nmodel_id=\"fixture\"\n[ui]\nlanguage=\"en\"\nfullscreen=true\n", fixture.URL)), 0600); err != nil {
		t.Fatal(err)
	}
	themeDir := filepath.Join(config, "themes")
	if err := os.MkdirAll(themeDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(themeDir, "live.json"), []byte(`{"name":"live","extends":"live-parent"}`), 0600); err != nil {
		t.Fatal(err)
	}
	writeLiveParent := func(rgb string) {
		t.Helper()
		data := fmt.Sprintf(`{"name":"live-parent","highlights":{"Normal":{"bg":"#%[1]s"},"NormalFloat":{"bg":"#%[1]s"},"CursorLine":{"bg":"#%[1]s"},"TabLineSel":{"bg":"#%[1]s"}}}`, rgb)
		if err := os.WriteFile(filepath.Join(themeDir, "live-parent.json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeLiveParent("123456")
	socket := filepath.Join(dir, "tmux.sock")
	run := func(args ...string) ([]byte, error) {
		c := exec.Command(tmux, append([]string{"-S", socket}, args...)...)
		c.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"), "XDG_STATE_HOME=" + filepath.Join(home, ".local", "state"), "TERM=xterm-256color", "GORACE=log_path=" + filepath.Join(dir, "race")}
		return c.CombinedOutput()
	}
	defer func() {
		_, _ = run("kill-server")
		logs, _ := filepath.Glob(filepath.Join(dir, "race.*"))
		if len(logs) > 0 {
			t.Errorf("race detector reported %d process(es); see test logs", len(logs))
			for _, path := range logs {
				if data, err := os.ReadFile(path); err == nil {
					t.Log(string(data))
				}
			}
		}
	}()
	if out, err := run("-f", "/dev/null", "new-session", "-d", "-x", "100", "-y", "30", "-c", workspace, binary); err != nil {
		t.Fatalf("start: %v: %s", err, out)
	}
	wait := func(pred func(string) bool) string {
		t.Helper()
		deadline := time.Now().Add(12 * time.Second)
		var screen []byte
		for time.Now().Before(deadline) {
			screen, _ = run("capture-pane", "-p", "-e", "-N")
			if pred(string(screen)) {
				return string(screen)
			}
			time.Sleep(80 * time.Millisecond)
		}
		t.Fatalf("timed out; screen:\n%s", screen)
		return ""
	}
	keys := func(args ...string) {
		t.Helper()
		if out, err := run(append([]string{"send-keys"}, args...)...); err != nil {
			t.Fatalf("keys: %v: %s", err, out)
		}
	}
	checkDefaultColors := func(capture, active, inactive string) {
		t.Helper()
		screen := cvt.NewEmulator(100, 30)
		_, _ = screen.Write([]byte("\x1b[?7l" + strings.ReplaceAll(strings.TrimSuffix(capture, "\n"), "\n", "\r\n")))
		black := color.RGBA{A: 255}
		white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
		barBG := color.RGBA{R: 48, G: 48, B: 48, A: 255}
		inactiveFG := color.RGBA{R: 170, G: 170, B: 170, A: 255}
		checkCell := func(label string, x, y int, fg, bg color.Color) {
			t.Helper()
			cell := screen.CellAt(x, y)
			if cell == nil {
				t.Errorf("%s at (%d, %d): missing cell", label, x, y)
				return
			}
			if cell.Style.Bg == nil || color.RGBAModel.Convert(cell.Style.Bg) != bg ||
				(fg != nil && (cell.Style.Fg == nil || color.RGBAModel.Convert(cell.Style.Fg) != fg)) {
				t.Errorf("%s at (%d, %d): fg=%v bg=%v, want fg=%v bg=%v", label, x, y, cell.Style.Fg, cell.Style.Bg, fg, bg)
			}
		}
		for y, row := range strings.Split(ansi.Strip(capture), "\n") {
			if y == 0 {
				for _, tab := range []struct {
					name   string
					fg, bg color.Color
				}{{active, white, black}, {inactive, inactiveFG, barBG}} {
					before, _, found := strings.Cut(row, tab.name)
					if !found {
						t.Fatalf("missing %s in tab bar: %q", tab.name, row)
					}
					checkCell(tab.name, ansi.StringWidth(before), y, tab.fg, tab.bg)
				}
			}
			if before, _, found := strings.Cut(row, "PALETTE-ANSWER"); found {
				checkCell("assistant text", ansi.StringWidth(before), y, white, black)
				checkCell("assistant row tail", 99, y, nil, black)
			}
		}
		checkCell("tab list control", 0, 0, nil, barBG)
		checkCell("tab fill", 70, 0, nil, barBG)
		checkCell("new-tab control", 99, 0, nil, barBG)
		checkCell("empty document row", 70, 10, nil, black)
	}
	wait(func(s string) bool { return strings.Contains(s, "›") && hasFooterTheme(s, "default") })
	keys("i")
	keys("-l", "palette-probe")
	keys("Enter")
	wait(func(s string) bool { return strings.Contains(s, "PALETTE-ANSWER") })
	keys("M-n")
	checkDefaultColors(wait(func(s string) bool {
		return strings.Contains(s, "New") && strings.Contains(s, "›") && !strings.Contains(s, "PALETTE-ANSWER")
	}), "New", "Main")
	keys("M-Left")
	checkDefaultColors(wait(func(s string) bool { return strings.Contains(s, "PALETTE-ANSWER") }), "Main", "New")
	keys("M-Right")
	wait(func(s string) bool { return strings.Contains(s, "New") && !strings.Contains(s, "PALETTE-ANSWER") })
	keys("-l", ":theme blue")
	keys("Enter")
	wait(func(s string) bool { return strings.Contains(s, "Color theme: blue") })
	keys("M-Left")
	// Blue's session background differs from default; inspect the child screen,
	// not merely the host tab bar, to verify the theme crossed processes.
	wait(func(s string) bool {
		_, body, _ := strings.Cut(s, "\n")
		return strings.Contains(body, "48;2;0;0;135") || strings.Contains(body, "48;2;0;95;175")
	})
	keys("i")
	keys("-l", "long-running-task")
	keys("Enter")
	select {
	case body := <-started:
		if !strings.Contains(body, "long-running-task") || strings.Contains(body, "/theme") || strings.Contains(body, ":theme") {
			t.Fatalf("unexpected model request: %s", body)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("model request did not start")
	}
	keys("M-Right")
	wait(func(s string) bool {
		_, body, _ := strings.Cut(s, "\n")
		return strings.Contains(body, "›") && strings.Contains(body, "48;2;0;0;135")
	})
	keys("-l", ":theme default")
	keys("Enter")
	wait(func(s string) bool { return strings.Contains(s, "Color theme: default") })
	keys("M-Left")
	checkDefaultColors(wait(func(s string) bool {
		_, body, _ := strings.Cut(s, "\n")
		return strings.Contains(body, "48;2;0;0;0") && strings.Contains(body, "Generating")
	}), "Main", "New")
	keys("M-Right")
	checkDefaultColors(wait(func(s string) bool {
		_, body, _ := strings.Cut(s, "\n")
		return strings.Contains(body, "48;2;0;0;0") && strings.Contains(body, "›")
	}), "New", "Main")
	keys("-l", ":theme blue")
	keys("Enter")
	wait(func(s string) bool { return strings.Contains(s, "Color theme: blue") })
	keys("M-Left")
	wait(func(s string) bool {
		_, body, _ := strings.Cut(s, "\n")
		return hasFooterTheme(s, "blue") && strings.Contains(body, "Generating") && (strings.Contains(body, "48;2;0;0;135") || strings.Contains(body, "48;2;0;95;175"))
	})
	// A single file update must repaint the host and both child processes
	// without a second /theme command, including the busy background tab.
	keys("M-Right")
	wait(func(s string) bool {
		_, body, _ := strings.Cut(s, "\n")
		return strings.Contains(body, "›") && !strings.Contains(body, "PALETTE-ANSWER") && !strings.Contains(body, "Generating")
	})
	keys("-l", ":theme live")
	keys("Enter")
	wait(func(s string) bool { return strings.Contains(s, "Color theme: live") })
	keys("Enter")
	hasLiveColor := func(s, rgb string) bool {
		bar, body, _ := strings.Cut(s, "\n")
		return strings.Contains(bar, rgb) && strings.Contains(body, rgb) && hasFooterTheme(s, "live")
	}
	wait(func(s string) bool { return hasLiveColor(s, "48;2;18;52;86") })
	writeLiveParent("223344")
	wait(func(s string) bool { return hasLiveColor(s, "48;2;34;51;68") })
	keys("M-Left")
	// The fixture blocks the second response. No keys or model output can
	// restore the NORMAL reader between the parent edit and the next capture.
	waitForHistory := func(rgb string) {
		t.Helper()
		wait(func(s string) bool {
			_, body, _ := strings.Cut(s, "\n")
			text := ansi.Strip(body)
			return hasLiveColor(s, rgb) && strings.Contains(text, "Generating") &&
				strings.Contains(text, "palette-probe") && strings.Contains(text, "PALETTE-ANSWER")
		})
	}
	waitForHistory("48;2;34;51;68")
	writeLiveParent("345678")
	waitForHistory("48;2;52;86;120")
	select {
	case body := <-started:
		t.Fatalf("control leaked into model request: %s", body)
	case <-time.After(400 * time.Millisecond):
	}
	keys("M-q")
	waitForTestWindowExit(t, run)
}
