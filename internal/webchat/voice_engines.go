package webchat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/iamcheyan/hoshi/internal/subprocess"
)

const (
	ttsEngineAivis    = "aivisspeech"
	ttsEngineQwen317B = "qwen3-tts-1.7b"

	voiceModeCascade = "cascade"
	voiceModeHaru    = "haru-4b"

	defaultQwen3TTS17BModel = "mlx-community/Qwen3-TTS-12Hz-1.7B-CustomVoice-bf16"
	defaultAivisEndpoint    = "http://127.0.0.1:10101"
	smartTurnModelFile      = "smart-turn-v3.2-cpu.onnx"
	smartTurnModelURL       = "https://huggingface.co/pipecat-ai/smart-turn-v3/resolve/main/smart-turn-v3.2-cpu.onnx"
	haruHFRepo              = "higurashi-ai/Haru-4B"
)

// --- AivisSpeech Engine (VOICEVOX-compatible emotional Japanese TTS) ---

func (v *LocalVoice) hasAivisBinary() (string, bool) {
	if v.CacheDir == "" {
		return "", false
	}
	base := filepath.Join(v.CacheDir, "aivisspeech-engine")
	for _, pattern := range []string{
		filepath.Join(base, "run"),
		filepath.Join(base, "*", "run"),
	} {
		matches, _ := filepath.Glob(pattern)
		for _, p := range matches {
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				return p, true
			}
		}
	}
	return "", false
}

func (v *LocalVoice) ensureAivisServer(ctx context.Context, endpoint string) (string, error) {
	if endpoint == "" {
		endpoint = defaultAivisEndpoint
	}
	if probeLocalEndpoint(endpoint) {
		return endpoint, nil
	}
	runBin, ok := v.hasAivisBinary()
	if !ok {
		return "", fmt.Errorf("AivisSpeech Engine is not running or installed")
	}
	port := "10101"
	if u, err := url.Parse(endpoint); err == nil && u.Port() != "" {
		port = u.Port()
	}
	addr := "127.0.0.1:" + port

	v.aivisMu.Lock()
	if v.aivisCmd != nil && v.aivisAddr == addr && probeLocalEndpoint("http://"+addr) {
		v.aivisMu.Unlock()
		return "http://" + addr, nil
	}
	v.aivisMu.Unlock()

	cmd := exec.Command(runBin, "--host", "127.0.0.1", "--port", port)
	cmd.Dir = filepath.Dir(runBin)
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	subprocess.Isolate(cmd)
	if err := cmd.Start(); err != nil {
		return "", err
	}

	deadline := time.Now().Add(40 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			_ = cmd.Process.Kill()
			return "", ctx.Err()
		}
		if probeLocalEndpoint("http://" + addr) {
			ready = true
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if !ready {
		_ = cmd.Process.Kill()
		return "", fmt.Errorf("AivisSpeech Engine failed to start: %s", strings.TrimSpace(stderrBuf.String()))
	}

	v.aivisMu.Lock()
	if v.aivisCmd != nil && v.aivisCmd.Process != nil {
		_ = v.aivisCmd.Process.Kill()
	}
	v.aivisCmd = cmd
	v.aivisAddr = addr
	v.aivisMu.Unlock()

	go func(c *exec.Cmd) {
		_ = c.Wait()
		v.aivisMu.Lock()
		if v.aivisCmd == c {
			v.aivisCmd = nil
			v.aivisAddr = ""
		}
		v.aivisMu.Unlock()
	}(cmd)

	return "http://" + addr, nil
}

func (v *LocalVoice) resolveAivisSpeaker(ctx context.Context, endpoint string, configured int) int {
	if configured > 0 {
		return configured
	}
	v.aivisMu.Lock()
	cached := v.aivisDefaultSpeaker
	v.aivisMu.Unlock()
	if cached > 0 {
		return cached
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(endpoint, "/")+"/speakers", nil)
	if err != nil {
		return 888753760
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return 888753760
	}
	defer resp.Body.Close()
	var speakers []struct {
		Name   string `json:"name"`
		Styles []struct {
			Name string `json:"name"`
			ID   int    `json:"id"`
		} `json:"styles"`
	}
	if json.NewDecoder(resp.Body).Decode(&speakers) == nil {
		for _, sp := range speakers {
			if len(sp.Styles) > 0 {
				id := sp.Styles[0].ID
				v.aivisMu.Lock()
				v.aivisDefaultSpeaker = id
				v.aivisMu.Unlock()
				return id
			}
		}
	}
	return 888753760
}

func (v *LocalVoice) installAivisEngine(ctx context.Context, emit func(step, detail string), emitDownload func(step, label string, dl, tot int64, spd float64)) error {
	if _, ok := v.hasAivisBinary(); ok {
		emit("aivisspeech", "AivisSpeech Engine already installed.")
		return nil
	}
	arch := "x64"
	if runtime.GOARCH == "arm64" {
		arch = "arm64"
	}
	prefix := fmt.Sprintf("AivisSpeech-Engine-macOS-%s-", arch)
	emit("aivisspeech", "Checking latest AivisSpeech Engine release on GitHub…")
	type ghAsset struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	}
	var assets []ghAsset
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/Aivis-Project/AivisSpeech-Engine/releases/latest", nil)
	if err == nil {
		req.Header.Set("User-Agent", "hoshi-voice-setup")
		if resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req); err == nil {
			if resp.StatusCode == http.StatusOK {
				var rel struct {
					TagName string    `json:"tag_name"`
					Assets  []ghAsset `json:"assets"`
				}
				if json.NewDecoder(resp.Body).Decode(&rel) == nil {
					for _, a := range rel.Assets {
						if strings.HasPrefix(a.Name, prefix) && strings.Contains(a.Name, ".7z.") && !strings.HasSuffix(a.Name, ".txt") {
							assets = append(assets, a)
						}
					}
				}
			}
			resp.Body.Close()
		}
	}
	if len(assets) == 0 {
		ver := "1.3.1"
		name := fmt.Sprintf("%s%s.7z.001", prefix, ver)
		assets = []ghAsset{{
			Name: name,
			URL:  fmt.Sprintf("https://github.com/Aivis-Project/AivisSpeech-Engine/releases/download/%s/%s", ver, name),
		}}
	}
	sort.Slice(assets, func(i, j int) bool { return assets[i].Name < assets[j].Name })

	tmpDir := filepath.Join(v.CacheDir, "aivisspeech-download")
	if err := os.MkdirAll(tmpDir, 0700); err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	var downloaded []string
	for _, a := range assets {
		dst := filepath.Join(tmpDir, a.Name)
		emit("aivisspeech", "Downloading "+a.Name+" …")
		if err := downloadModelProgress(ctx, dst, a.URL, func(dl, tot int64, spd float64) {
			emitDownload("aivisspeech", "Downloading "+a.Name, dl, tot, spd)
		}); err != nil {
			return err
		}
		downloaded = append(downloaded, dst)
	}

	destDir := filepath.Join(v.CacheDir, "aivisspeech-engine")
	_ = os.RemoveAll(destDir)
	if err := os.MkdirAll(destDir, 0700); err != nil {
		return err
	}
	emit("aivisspeech", "Extracting AivisSpeech Engine…")
	if err := extract7zArchive(ctx, downloaded, tmpDir, destDir, func(line string) { emit("aivisspeech", line) }); err != nil {
		return err
	}
	runBin, ok := v.hasAivisBinary()
	if !ok {
		return fmt.Errorf("extracted AivisSpeech archive did not contain the 'run' binary")
	}
	_ = os.Chmod(runBin, 0755)
	xattr := exec.Command("xattr", "-dr", "com.apple.quarantine", destDir)
	subprocess.Isolate(xattr)
	_ = xattr.Run()
	emit("aivisspeech", "Installed AivisSpeech Engine at "+runBin)
	return nil
}

func extract7zArchive(ctx context.Context, downloaded []string, tmpDir, destDir string, emit func(string)) error {
	firstArchive := downloaded[0]
	if bin7z, ok := findBinary("7z"); ok {
		return runCommandStream(ctx, bin7z, []string{"x", "-y", "-o" + destDir, firstArchive}, func(line string) {
			if emit != nil && (strings.HasPrefix(line, "Extracting") || strings.Contains(line, "Everything is Ok")) {
				emit(line)
			}
		})
	}
	if bin7zz, ok := findBinary("7zz"); ok {
		return runCommandStream(ctx, bin7zz, []string{"x", "-y", "-o" + destDir, firstArchive}, nil)
	}
	if len(downloaded) == 1 {
		single := filepath.Join(tmpDir, "archive.7z")
		if err := os.Rename(firstArchive, single); err != nil {
			return err
		}
		return runCommandStream(ctx, "/usr/bin/tar", []string{"-xf", single, "-C", destDir}, nil)
	}
	return fmt.Errorf("7z is required to extract multi-part archive (brew install p7zip)")
}

// --- Smart Turn v3 (pipecat-ai/smart-turn-v3 8MB ONNX semantic turn detector) ---

func (v *LocalVoice) smartTurnModelPath() string {
	return filepath.Join(v.CacheDir, smartTurnModelFile)
}

func (v *LocalVoice) hasSmartTurn() bool {
	if _, ok := fileExistsNonEmpty(v.smartTurnModelPath()); !ok {
		return false
	}
	py := v.mlxVenvPython()
	if py == "" {
		return false
	}
	matches, _ := filepath.Glob(filepath.Join(v.CacheDir, "mlx-audio-venv", "lib", "python*", "site-packages", "onnxruntime"))
	return len(matches) > 0
}

func (v *LocalVoice) installSmartTurn(ctx context.Context, emit func(step, detail string), emitDownload func(step, label string, dl, tot int64, spd float64)) error {
	if _, ok := v.hasMLXAudio(); !ok {
		if err := v.installMLXVenvBase(ctx, emit); err != nil {
			return err
		}
	}
	uvPath, ok := findBinary("uv")
	if !ok {
		return fmt.Errorf("uv was not found in PATH")
	}
	py := v.mlxVenvPython()
	emit("smart-turn", "Installing onnxruntime + transformers into isolated voice venv…")
	if err := runCommandStream(ctx, uvPath, []string{"pip", "install", "--python", py, "onnxruntime", "transformers", "numpy"}, func(line string) {
		emit("smart-turn", line)
	}); err != nil {
		return err
	}
	modelPath := v.smartTurnModelPath()
	emit("smart-turn", "Downloading Smart Turn v3.2 ONNX model (~8.7 MB)…")
	if err := downloadModelProgress(ctx, modelPath, smartTurnModelURL, func(dl, tot int64, spd float64) {
		emitDownload("smart-turn", "Downloading "+smartTurnModelFile, dl, tot, spd)
	}); err != nil {
		return err
	}
	emit("smart-turn", "Warming up Smart Turn v3 server…")
	if _, err := v.ensureSmartTurnServer(ctx); err != nil {
		return err
	}
	emit("done", "Smart Turn v3 semantic turn detection is ready!")
	return nil
}

func (v *LocalVoice) ensureSmartTurnServer(ctx context.Context) (string, error) {
	if !v.hasSmartTurn() {
		return "", fmt.Errorf("Smart Turn v3 is not installed")
	}
	v.stMu.Lock()
	if v.stCmd != nil && v.stAddr != "" && probeLocalEndpoint("http://"+v.stAddr) {
		addr := v.stAddr
		v.stMu.Unlock()
		return addr, nil
	}
	v.stMu.Unlock()

	scriptPath := filepath.Join(v.CacheDir, "smart_turn_server.py")
	if err := os.WriteFile(scriptPath, []byte(smartTurnServerPy), 0600); err != nil {
		return "", err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	addr := fmt.Sprintf("127.0.0.1:%d", port)

	cmd := exec.Command(v.mlxVenvPython(), scriptPath, "--host", "127.0.0.1", "--port", fmt.Sprint(port), "--model", v.smartTurnModelPath())
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	subprocess.Isolate(cmd)
	if err := cmd.Start(); err != nil {
		return "", err
	}

	deadline := time.Now().Add(20 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			_ = cmd.Process.Kill()
			return "", ctx.Err()
		}
		if probeLocalEndpoint("http://" + addr) {
			ready = true
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !ready {
		_ = cmd.Process.Kill()
		return "", fmt.Errorf("smart-turn server failed to start: %s", strings.TrimSpace(stderrBuf.String()))
	}

	v.stMu.Lock()
	if v.stCmd != nil && v.stCmd.Process != nil {
		_ = v.stCmd.Process.Kill()
	}
	v.stCmd = cmd
	v.stAddr = addr
	v.stMu.Unlock()

	go func(c *exec.Cmd) {
		_ = c.Wait()
		v.stMu.Lock()
		if v.stCmd == c {
			v.stCmd = nil
			v.stAddr = ""
		}
		v.stMu.Unlock()
	}(cmd)
	return addr, nil
}

// PredictTurnComplete evaluates trailing 16kHz WAV speech prosody & grammar
// using Smart Turn v3 (~15-40ms on CPU) to decide whether the user finished speaking.
func (v *LocalVoice) PredictTurnComplete(ctx context.Context, wav []byte) (bool, float64, error) {
	addr, err := v.ensureSmartTurnServer(ctx)
	if err != nil {
		return true, 1.0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/predict", bytes.NewReader(wav))
	if err != nil {
		return true, 1.0, err
	}
	req.Header.Set("Content-Type", "audio/wav")
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return true, 1.0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return true, 1.0, fmt.Errorf("smart-turn HTTP %d", resp.StatusCode)
	}
	var out struct {
		Prediction  int     `json:"prediction"`
		Probability float64 `json:"probability"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return true, 1.0, err
	}
	return out.Prediction == 1, out.Probability, nil
}

// --- Haru-4B (higurashi-ai/Haru native full-duplex MLX model) ---

func (v *LocalVoice) hasHaru() bool {
	if v.CacheDir == "" {
		return false
	}
	matches, _ := filepath.Glob(filepath.Join(v.CacheDir, "mlx-audio-venv", "lib", "python*", "site-packages", "haru_mlx"))
	return len(matches) > 0
}

func (v *LocalVoice) installMLXVenvBase(ctx context.Context, emit func(step, detail string)) error {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return fmt.Errorf("MLX voice engines require Apple Silicon macOS")
	}
	uvPath, ok := findBinary("uv")
	if !ok {
		return fmt.Errorf("uv was not found in PATH; install uv first (brew install uv)")
	}
	venvDir := filepath.Join(v.CacheDir, "mlx-audio-venv")
	if err := os.MkdirAll(v.CacheDir, 0700); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(venvDir, "bin", "python")); err != nil {
		emit("mlx", "Creating isolated Python 3.12 environment via uv…")
		if err := runCommandStream(ctx, uvPath, []string{"venv", "--python", "3.12", venvDir}, func(line string) {
			emit("mlx", line)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (v *LocalVoice) installHaru(ctx context.Context, emit func(step, detail string)) error {
	if err := v.installMLXVenvBase(ctx, emit); err != nil {
		return err
	}
	uvPath, ok := findBinary("uv")
	if !ok {
		return fmt.Errorf("uv was not found in PATH")
	}
	py := v.mlxVenvPython()
	emit("haru", "Installing haru-speech-mlx (Apple Silicon MLX full-duplex engine) from GitHub…")
	if err := runCommandStream(ctx, uvPath, []string{
		"pip", "install", "--python", py,
		"git+https://github.com/higurashi-ai/Haru.git#subdirectory=haru_mlx",
		"fastapi", "uvicorn[standard]", "websockets",
	}, func(line string) {
		emit("haru", line)
	}); err != nil {
		return err
	}
	emit("haru", "Pre-downloading Haru-4B checkpoint from Hugging Face (~10 GB on first install)…")
	dlScript := `from huggingface_hub import snapshot_download; print(snapshot_download("higurashi-ai/Haru-4B"))`
	if err := runCommandStream(ctx, py, []string{"-c", dlScript}, func(line string) {
		emit("haru", line)
	}); err != nil {
		return err
	}
	emit("done", "Haru-4B (MLX native full-duplex) is ready! Switch Voice Mode to Haru-4B to start.")
	return nil
}

func (v *LocalVoice) ensureHaruServer(ctx context.Context) (string, error) {
	if !v.hasHaru() {
		return "", fmt.Errorf("Haru-4B (haru-speech-mlx) is not installed")
	}
	v.haruMu.Lock()
	if v.haruCmd != nil && v.haruAddr != "" && probeLocalEndpoint("http://"+v.haruAddr) {
		addr := v.haruAddr
		v.haruMu.Unlock()
		return addr, nil
	}
	v.haruMu.Unlock()

	scriptPath := filepath.Join(v.CacheDir, "haru_bridge.py")
	if err := os.WriteFile(scriptPath, []byte(haruBridgePy), 0600); err != nil {
		return "", err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	addr := fmt.Sprintf("127.0.0.1:%d", port)

	cmd := exec.Command(v.mlxVenvPython(), scriptPath, "--host", "127.0.0.1", "--port", fmt.Sprint(port), "--repo", haruHFRepo, "--quantize", "8")
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	subprocess.Isolate(cmd)
	if err := cmd.Start(); err != nil {
		return "", err
	}

	deadline := time.Now().Add(25 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			_ = cmd.Process.Kill()
			return "", ctx.Err()
		}
		if probeLocalEndpoint("http://" + addr) {
			ready = true
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if !ready {
		_ = cmd.Process.Kill()
		return "", fmt.Errorf("Haru MLX server failed to start: %s", strings.TrimSpace(stderrBuf.String()))
	}

	v.haruMu.Lock()
	if v.haruCmd != nil && v.haruCmd.Process != nil {
		_ = v.haruCmd.Process.Kill()
	}
	v.haruCmd = cmd
	v.haruAddr = addr
	v.haruMu.Unlock()

	go func(c *exec.Cmd) {
		_ = c.Wait()
		v.haruMu.Lock()
		if v.haruCmd == c {
			v.haruCmd = nil
			v.haruAddr = ""
		}
		v.haruMu.Unlock()
	}(cmd)

	return addr, nil
}

// ensureHaruReferenceAudio ensures a clean 4-6s reference WAV exists for Haru-4B
// voice cloning, synthesizing one automatically with the user's best local TTS if needed.
func (v *LocalVoice) ensureHaruReferenceAudio(ctx context.Context, lang string) string {
	norm := normalizeWhisperLang(lang)
	if norm == "auto" {
		norm = "ja"
	}
	refPath := filepath.Join(v.CacheDir, "haru-ref-"+norm+".wav")
	if _, ok := fileExistsNonEmpty(refPath); ok {
		return refPath
	}
	var sample string
	switch norm {
	case "zh":
		sample = "你好，很高兴认识你！今天天气真不错，我们像朋友一样轻松聊天吧。"
	case "en":
		sample = "Hi there, it is really nice to talk with you today! Let's have a relaxed, natural conversation."
	default:
		sample = "こんにちは！お話しできてとても嬉しいです。今日はどんな一日でしたか？気軽に日本語で話しましょうね。"
	}
	if data, _, err := v.SpeakLang(ctx, sample, norm); err == nil && len(data) > 0 {
		_ = os.MkdirAll(v.CacheDir, 0700)
		if os.WriteFile(refPath, data, 0600) == nil {
			return refPath
		}
	}
	return ""
}
