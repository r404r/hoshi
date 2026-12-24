package webchat

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/iamcheyan/hoshi/internal/subprocess"
)

const (
	whisperTurboModelID = "large-v3-turbo"
	whisperSmallModelID = "small"
	whisperTurboFile    = "ggml-large-v3-turbo-q5_0.bin"
	whisperSmallFile    = "ggml-small.bin"
	whisperTurboURL     = "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-large-v3-turbo-q5_0.bin"
	whisperSmallURL     = "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-small.bin"
	piperModelURL       = "https://huggingface.co/rhasspy/piper-voices/resolve/main/zh/zh_CN/huayan/medium/zh_CN-huayan-medium.onnx"
	piperConfigURL      = "https://huggingface.co/rhasspy/piper-voices/resolve/main/zh/zh_CN/huayan/medium/zh_CN-huayan-medium.onnx.json"

	ttsEngineAuto     = "auto"
	ttsEngineQwen3    = "qwen3-tts"
	ttsEngineKokoro   = "kokoro"
	ttsEngineVoicevox = "voicevox"
	ttsEnginePiper    = "piper"
	ttsEngineMacSay   = "macos-say"

	defaultQwen3TTSModel    = "mlx-community/Qwen3-TTS-12Hz-0.6B-CustomVoice-bf16"
	defaultKokoroTTSModel   = "mlx-community/Kokoro-82M-bf16"
	defaultVoicevoxEndpoint = "http://127.0.0.1:50021"
	defaultVoicevoxSpeaker  = 8 // 春日部つむぎ (natural friendly Japanese conversational voice)
)

// VoiceConfig holds persisted user preferences for the local offline voice agent.
type VoiceConfig struct {
	VoiceMode        string `json:"voice_mode"`                  // "cascade" (Qwen4 + Whisper + TTS) | "haru-4b" (Native full-duplex MLX)
	SmartTurn        *bool  `json:"smart_turn,omitempty"`        // Enable Smart Turn v3 semantic prosody turn detection (default true when installed)
	WhisperModel     string `json:"whisper_model"`               // "large-v3-turbo" (default) or "small"
	TTSEngine        string `json:"tts_engine"`                  // "auto" | "aivisspeech" | "qwen3-tts-1.7b" | "qwen3-tts" | "kokoro" | "voicevox" | "piper" | "macos-say"
	TTSEndpoint      string `json:"tts_endpoint,omitempty"`      // Optional custom local OpenAI-compatible TTS URL
	TTSModel         string `json:"tts_model,omitempty"`         // Optional custom TTS model override
	TTSVoice         string `json:"tts_voice,omitempty"`         // "auto" or explicit voice name
	VoicevoxEndpoint string `json:"voicevox_endpoint,omitempty"` // Default http://127.0.0.1:50021
	VoicevoxSpeaker  int    `json:"voicevox_speaker,omitempty"`  // Default 8 (春日部つむぎ)
	AivisEndpoint    string `json:"aivis_endpoint,omitempty"`    // Default http://127.0.0.1:10101
	AivisSpeaker     int    `json:"aivis_speaker,omitempty"`     // 0 = auto first speaker from /speakers
}

// VoiceComponent describes one dependency of the offline local voice pipeline.
type VoiceComponent struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
	Required  bool   `json:"required"`
	Detail    string `json:"detail,omitempty"`
}

// InstallProgress reports live progress for background voice downloads/installs.
type InstallProgress struct {
	Target       string  `json:"target,omitempty"`
	Step         string  `json:"step,omitempty"`
	Message      string  `json:"message,omitempty"`
	Percent      float64 `json:"percent,omitempty"`
	DownloadedMB float64 `json:"downloaded_mb,omitempty"`
	TotalMB      float64 `json:"total_mb,omitempty"`
	SpeedMBps    float64 `json:"speed_mbps,omitempty"`
}

// VoiceStatus reports readiness and installation guidance for offline local voice.
type VoiceStatus struct {
	OS                   string           `json:"os"`
	Ready                bool             `json:"ready"`
	ASRReady             bool             `json:"asr_ready"`
	TTSReady             bool             `json:"tts_ready"`
	STTEngine            string           `json:"stt_engine"`
	TTSEngine            string           `json:"tts_engine"`
	MLXAudioInstalled    bool             `json:"mlx_audio_installed"`
	VoicevoxRunning      bool             `json:"voicevox_running"`
	AivisInstalled       bool             `json:"aivis_installed"`
	SmartTurnInstalled   bool             `json:"smart_turn_installed"`
	HaruInstalled        bool             `json:"haru_installed"`
	CanAutoInstall       bool             `json:"can_auto_install"`
	CanInstallMLX        bool             `json:"can_install_mlx"`
	CanInstallVV         bool             `json:"can_install_voicevox"`
	CanInstallAivis      bool             `json:"can_install_aivis"`
	CanInstallSmartTurn  bool             `json:"can_install_smart_turn"`
	CanInstallHaru       bool             `json:"can_install_haru"`
	Installing           bool             `json:"installing"`
	InstallProgress      *InstallProgress `json:"install_progress,omitempty"`
	InstallCommand       string           `json:"install_command"`
	Config               VoiceConfig      `json:"config"`
	Components           []VoiceComponent `json:"components"`
}

func (s VoiceStatus) EngineSummary() string {
	stt := s.STTEngine
	if stt == "" {
		stt = "whisper.cpp"
	}
	return stt + " + " + ttsEngineLabel(s.TTSEngine)
}

func ttsEngineLabel(engine string) string {
	switch engine {
	case ttsEngineAuto:
		return "Auto TTS"
	case ttsEngineAivis:
		return "AivisSpeech"
	case ttsEngineQwen317B:
		return "Qwen3-TTS 1.7B (MLX)"
	case ttsEngineQwen3:
		return "Qwen3-TTS 0.6B (MLX)"
	case ttsEngineKokoro:
		return "Kokoro-82M (MLX)"
	case "kokoro-http":
		return "Local OpenAI TTS"
	case ttsEngineVoicevox:
		return "VOICEVOX"
	case ttsEnginePiper:
		return "Piper"
	case ttsEngineMacSay:
		return "macOS Say"
	default:
		return engine
	}
}

// LocalVoice manages persistent whisper-server / whisper-cli and local TTS
// engines (MLX-Audio Qwen3-TTS & Kokoro-82M, VOICEVOX, Piper, or macOS Say).
type LocalVoice struct {
	CacheDir                                     string
	WhisperServerBin, WhisperBin, WhisperModel   string
	PiperBin, PiperModel, PiperConfig, FFmpegBin string
	configMu                                     sync.RWMutex
	config                                       VoiceConfig
	setupMu                                      sync.Mutex
	installing                                   bool
	installProg                                  InstallProgress
	wsMu                                         sync.Mutex
	wsCmd                                        *exec.Cmd
	wsAddr                                       string
	wsModel                                      string
	wsLastUse                                    time.Time
	mlxMu                                        sync.Mutex
	mlxCmd                                       *exec.Cmd
	mlxAddr                                      string
	vvMu                                         sync.Mutex
	vvCmd                                        *exec.Cmd
	vvAddr                                       string
	aivisMu                                      sync.Mutex
	aivisCmd                                     *exec.Cmd
	aivisAddr                                    string
	aivisDefaultSpeaker                          int
	stMu                                         sync.Mutex
	stCmd                                        *exec.Cmd
	stAddr                                       string
	haruMu                                       sync.Mutex
	haruCmd                                      *exec.Cmd
	haruAddr                                     string
}

func NewLocalVoice() *LocalVoice {
	cache, err := os.UserCacheDir()
	if err != nil {
		cache = filepath.Join(os.TempDir(), "hoshi-cache")
	}
	root := filepath.Join(cache, "hoshi", "voice")
	v := &LocalVoice{
		CacheDir:         root,
		WhisperServerBin: envOr("HOSHI_WHISPER_SERVER_BIN", "whisper-server"),
		WhisperBin:       envOr("HOSHI_WHISPER_BIN", "whisper-cli"),
		WhisperModel:     strings.TrimSpace(os.Getenv("HOSHI_WHISPER_MODEL")),
		PiperBin:         envOr("HOSHI_PIPER_BIN", "piper"),
		PiperModel:       envOr("HOSHI_PIPER_MODEL", filepath.Join(root, "zh_CN-huayan-medium.onnx")),
		PiperConfig:      envOr("HOSHI_PIPER_CONFIG", filepath.Join(root, "zh_CN-huayan-medium.onnx.json")),
		FFmpegBin:        envOr("HOSHI_FFMPEG_BIN", "ffmpeg"),
		config: VoiceConfig{
			VoiceMode:        voiceModeCascade,
			WhisperModel:     whisperTurboModelID,
			TTSEngine:        ttsEngineAuto,
			TTSEndpoint:      strings.TrimSpace(os.Getenv("HOSHI_TTS_ENDPOINT")),
			TTSModel:         strings.TrimSpace(os.Getenv("HOSHI_TTS_MODEL")),
			TTSVoice:         envOr("HOSHI_TTS_VOICE", "auto"),
			VoicevoxEndpoint: envOr("HOSHI_VOICEVOX_ENDPOINT", defaultVoicevoxEndpoint),
			VoicevoxSpeaker:  defaultVoicevoxSpeaker,
			AivisEndpoint:    envOr("HOSHI_AIVIS_ENDPOINT", defaultAivisEndpoint),
		},
	}
	v.loadConfig()
	return v
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func (v *LocalVoice) configPath() string {
	return filepath.Join(v.CacheDir, "voice-config.json")
}

func (v *LocalVoice) mlxVenvPython() string {
	if v.CacheDir == "" {
		return ""
	}
	return filepath.Join(v.CacheDir, "mlx-audio-venv", "bin", "python")
}

func (v *LocalVoice) hasMLXAudio() (string, bool) {
	py := v.mlxVenvPython()
	if py != "" {
		if info, err := os.Stat(py); err == nil && !info.IsDir() && info.Mode()&0111 != 0 {
			// Also confirm mlx_audio package exists in venv site-packages or bin.
			srv := filepath.Join(filepath.Dir(py), "mlx_audio.server")
			if _, err := os.Stat(srv); err == nil {
				return py, true
			}
			matches, _ := filepath.Glob(filepath.Join(v.CacheDir, "mlx-audio-venv", "lib", "python*", "site-packages", "mlx_audio"))
			if len(matches) > 0 {
				return py, true
			}
		}
	}
	if srv, ok := findBinary("mlx_audio.server"); ok {
		return srv, true
	}
	return "", false
}

func validTTSEngine(engine string) bool {
	switch engine {
	case "", ttsEngineAuto, ttsEngineAivis, ttsEngineQwen317B, ttsEngineQwen3, ttsEngineKokoro, ttsEngineVoicevox, ttsEnginePiper, ttsEngineMacSay:
		return true
	default:
		return false
	}
}

func (v *LocalVoice) loadConfig() {
	if v.CacheDir == "" {
		return
	}
	data, err := os.ReadFile(v.configPath())
	if err != nil {
		return
	}
	var saved VoiceConfig
	if json.Unmarshal(data, &saved) != nil {
		return
	}
	v.configMu.Lock()
	defer v.configMu.Unlock()
	if saved.VoiceMode == voiceModeCascade || saved.VoiceMode == voiceModeHaru {
		v.config.VoiceMode = saved.VoiceMode
	}
	if saved.SmartTurn != nil {
		b := *saved.SmartTurn
		v.config.SmartTurn = &b
	}
	if saved.WhisperModel == whisperTurboModelID || saved.WhisperModel == whisperSmallModelID {
		v.config.WhisperModel = saved.WhisperModel
	}
	if validTTSEngine(saved.TTSEngine) && saved.TTSEngine != "" {
		v.config.TTSEngine = saved.TTSEngine
	}
	if saved.TTSEndpoint != "" && isLoopbackURL(saved.TTSEndpoint) {
		v.config.TTSEndpoint = saved.TTSEndpoint
	}
	if saved.TTSModel != "" && !strings.EqualFold(saved.TTSModel, "kokoro") && !strings.EqualFold(saved.TTSModel, "qwen3-tts") {
		v.config.TTSModel = saved.TTSModel
	}
	if saved.TTSVoice != "" {
		v.config.TTSVoice = saved.TTSVoice
	}
	if saved.VoicevoxEndpoint != "" && isLoopbackURL(saved.VoicevoxEndpoint) {
		v.config.VoicevoxEndpoint = saved.VoicevoxEndpoint
	}
	if saved.VoicevoxSpeaker >= 0 {
		v.config.VoicevoxSpeaker = saved.VoicevoxSpeaker
	}
	if saved.AivisEndpoint != "" && isLoopbackURL(saved.AivisEndpoint) {
		v.config.AivisEndpoint = saved.AivisEndpoint
	}
	if saved.AivisSpeaker >= 0 {
		v.config.AivisSpeaker = saved.AivisSpeaker
	}
}

func (v *LocalVoice) Config() VoiceConfig {
	v.configMu.RLock()
	defer v.configMu.RUnlock()
	cfg := v.config
	if cfg.VoiceMode == "" {
		cfg.VoiceMode = voiceModeCascade
	}
	if cfg.SmartTurn == nil {
		on := true
		cfg.SmartTurn = &on
	}
	if cfg.WhisperModel == "" {
		cfg.WhisperModel = whisperTurboModelID
	}
	if cfg.TTSEngine == "" {
		cfg.TTSEngine = ttsEngineAuto
	}
	if cfg.TTSVoice == "" {
		cfg.TTSVoice = "auto"
	}
	if cfg.VoicevoxEndpoint == "" {
		cfg.VoicevoxEndpoint = defaultVoicevoxEndpoint
	}
	if cfg.AivisEndpoint == "" {
		cfg.AivisEndpoint = defaultAivisEndpoint
	}
	return cfg
}

func (v *LocalVoice) UpdateConfig(next VoiceConfig) (VoiceConfig, error) {
	if next.VoiceMode != "" && next.VoiceMode != voiceModeCascade && next.VoiceMode != voiceModeHaru {
		return VoiceConfig{}, fmt.Errorf("unsupported voice mode %q", next.VoiceMode)
	}
	if next.WhisperModel != "" && next.WhisperModel != whisperTurboModelID && next.WhisperModel != whisperSmallModelID {
		return VoiceConfig{}, fmt.Errorf("unsupported whisper model %q", next.WhisperModel)
	}
	if !validTTSEngine(next.TTSEngine) {
		return VoiceConfig{}, fmt.Errorf("unsupported TTS engine %q", next.TTSEngine)
	}
	next.TTSEndpoint = strings.TrimSpace(next.TTSEndpoint)
	if next.TTSEndpoint != "" && !isLoopbackURL(next.TTSEndpoint) {
		return VoiceConfig{}, fmt.Errorf("local TTS endpoint must use localhost or a loopback address")
	}
	next.VoicevoxEndpoint = strings.TrimSpace(next.VoicevoxEndpoint)
	if next.VoicevoxEndpoint != "" && !isLoopbackURL(next.VoicevoxEndpoint) {
		return VoiceConfig{}, fmt.Errorf("VOICEVOX endpoint must use localhost or a loopback address")
	}
	next.AivisEndpoint = strings.TrimSpace(next.AivisEndpoint)
	if next.AivisEndpoint != "" && !isLoopbackURL(next.AivisEndpoint) {
		return VoiceConfig{}, fmt.Errorf("AivisSpeech endpoint must use localhost or a loopback address")
	}
	if next.VoicevoxSpeaker < 0 || next.VoicevoxSpeaker > 10000 {
		return VoiceConfig{}, fmt.Errorf("invalid VOICEVOX speaker ID")
	}
	next.TTSModel = strings.TrimSpace(next.TTSModel)
	if strings.EqualFold(next.TTSModel, "kokoro") || strings.EqualFold(next.TTSModel, "qwen3-tts") {
		next.TTSModel = ""
	}
	next.TTSVoice = strings.TrimSpace(next.TTSVoice)

	v.configMu.Lock()
	modelChanged := next.WhisperModel != "" && next.WhisperModel != v.config.WhisperModel
	if next.VoiceMode != "" {
		v.config.VoiceMode = next.VoiceMode
	}
	if next.SmartTurn != nil {
		b := *next.SmartTurn
		v.config.SmartTurn = &b
	}
	if next.WhisperModel != "" {
		v.config.WhisperModel = next.WhisperModel
	}
	if next.TTSEngine != "" {
		v.config.TTSEngine = next.TTSEngine
	}
	v.config.TTSEndpoint = next.TTSEndpoint
	v.config.TTSModel = next.TTSModel
	if next.TTSVoice != "" {
		v.config.TTSVoice = next.TTSVoice
	} else {
		v.config.TTSVoice = "auto"
	}
	if next.VoicevoxEndpoint != "" {
		v.config.VoicevoxEndpoint = next.VoicevoxEndpoint
	} else if v.config.VoicevoxEndpoint == "" {
		v.config.VoicevoxEndpoint = defaultVoicevoxEndpoint
	}
	if next.VoicevoxSpeaker >= 0 {
		v.config.VoicevoxSpeaker = next.VoicevoxSpeaker
	}
	if next.AivisEndpoint != "" {
		v.config.AivisEndpoint = next.AivisEndpoint
	} else if v.config.AivisEndpoint == "" {
		v.config.AivisEndpoint = defaultAivisEndpoint
	}
	if next.AivisSpeaker >= 0 {
		v.config.AivisSpeaker = next.AivisSpeaker
	}
	updated := v.config
	v.configMu.Unlock()

	if v.CacheDir != "" {
		if err := os.MkdirAll(v.CacheDir, 0700); err != nil {
			return updated, err
		}
		data, err := json.MarshalIndent(updated, "", "  ")
		if err != nil {
			return updated, err
		}
		if err := os.WriteFile(v.configPath(), append(data, '\n'), 0600); err != nil {
			return updated, err
		}
	}
	if modelChanged {
		v.stopWhisperServer()
	}
	return updated, nil
}

func isLoopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (v *LocalVoice) activeWhisperModel() (id, path, dlURL string) {
	if v.WhisperModel != "" {
		return "custom", v.WhisperModel, whisperSmallURL
	}
	cfg := v.Config()
	if cfg.WhisperModel == whisperSmallModelID {
		return whisperSmallModelID, filepath.Join(v.CacheDir, whisperSmallFile), whisperSmallURL
	}
	return whisperTurboModelID, filepath.Join(v.CacheDir, whisperTurboFile), whisperTurboURL
}

// findBinary checks PATH and common macOS/user tool directories so detached
// background services reliably locate Homebrew, pyenv, and uv tools.
func findBinary(name string) (string, bool) {
	if strings.TrimSpace(name) == "" {
		return "", false
	}
	if path, err := exec.LookPath(name); err == nil {
		return path, true
	}
	if filepath.IsAbs(name) {
		return "", false
	}
	home, _ := os.UserHomeDir()
	dirs := []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin"}
	if home != "" {
		dirs = append(dirs,
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, ".pyenv", "shims"),
			filepath.Join(home, ".cargo", "bin"),
		)
	}
	dirs = append(dirs, "/run/current-system/sw/bin")
	for _, dir := range dirs {
		candidate := filepath.Join(dir, name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Mode()&0111 != 0 {
			return candidate, true
		}
	}
	return "", false
}

func hasMacSay() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	_, okSay := findBinary("say")
	_, okConv := findBinary("afconvert")
	return okSay && okConv
}

func fileExistsNonEmpty(path string) (int64, bool) {
	if path == "" {
		return 0, false
	}
	st, err := os.Stat(path)
	if err != nil || st.IsDir() || st.Size() == 0 {
		return 0, false
	}
	return st.Size(), true
}

func probeLocalEndpoint(endpoint string) bool {
	if !isLoopbackURL(endpoint) {
		return false
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return false
	}
	conn, err := net.DialTimeout("tcp", u.Host, 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func (v *LocalVoice) hasVoicevoxBinary() (string, bool) {
	if v.CacheDir == "" {
		return "", false
	}
	base := filepath.Join(v.CacheDir, "voicevox-engine")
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

func (v *LocalVoice) ensureVoicevoxServer(ctx context.Context, endpoint string) (string, error) {
	if endpoint != "" && probeLocalEndpoint(endpoint) {
		return endpoint, nil
	}
	runBin, ok := v.hasVoicevoxBinary()
	if !ok {
		return "", fmt.Errorf("VOICEVOX engine is not running or installed")
	}
	port := "50021"
	if u, err := url.Parse(endpoint); err == nil && u.Port() != "" {
		port = u.Port()
	}
	addr := "127.0.0.1:" + port

	v.vvMu.Lock()
	if v.vvCmd != nil && v.vvAddr == addr && probeLocalEndpoint("http://"+addr) {
		v.vvMu.Unlock()
		return "http://" + addr, nil
	}
	v.vvMu.Unlock()

	cmd := exec.Command(runBin, "--host", "127.0.0.1", "--port", port)
	cmd.Dir = filepath.Dir(runBin)
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	subprocess.Isolate(cmd)
	if err := cmd.Start(); err != nil {
		return "", err
	}

	deadline := time.Now().Add(30 * time.Second)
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
		time.Sleep(250 * time.Millisecond)
	}
	if !ready {
		_ = cmd.Process.Kill()
		return "", fmt.Errorf("VOICEVOX engine failed to start: %s", strings.TrimSpace(stderrBuf.String()))
	}

	v.vvMu.Lock()
	if v.vvCmd != nil && v.vvCmd.Process != nil {
		_ = v.vvCmd.Process.Kill()
	}
	v.vvCmd = cmd
	v.vvAddr = addr
	v.vvMu.Unlock()

	go func(c *exec.Cmd) {
		_ = c.Wait()
		v.vvMu.Lock()
		if v.vvCmd == c {
			v.vvCmd = nil
			v.vvAddr = ""
		}
		v.vvMu.Unlock()
	}(cmd)

	return "http://" + addr, nil
}

func (v *LocalVoice) Ready() bool {
	return v.Status().Ready
}

func (v *LocalVoice) resolveEffectiveTTSEngine(cfg VoiceConfig, hasMLX, aivisReady, vvUp, customUp, hasPiper, macSay bool) (engine string, ready bool, detail string) {
	switch cfg.TTSEngine {
	case ttsEngineAivis:
		if aivisReady {
			return ttsEngineAivis, true, cfg.AivisEndpoint
		}
		return ttsEngineAivis, macSay || hasMLX || vvUp, "AivisSpeech not installed"
	case ttsEngineQwen317B:
		if customUp {
			return ttsEngineQwen317B, true, cfg.TTSEndpoint
		}
		if hasMLX {
			return ttsEngineQwen317B, true, defaultQwen3TTS17BModel
		}
		return ttsEngineQwen317B, macSay || hasPiper, "mlx-audio not installed"
	case ttsEngineQwen3:
		if customUp {
			return ttsEngineQwen3, true, cfg.TTSEndpoint
		}
		if hasMLX {
			return ttsEngineQwen3, true, defaultQwen3TTSModel
		}
		return ttsEngineQwen3, macSay || hasPiper, "mlx-audio not installed"
	case ttsEngineKokoro:
		if customUp {
			return ttsEngineKokoro, true, cfg.TTSEndpoint
		}
		if hasMLX {
			return ttsEngineKokoro, true, defaultKokoroTTSModel
		}
		return ttsEngineKokoro, macSay || hasPiper, "mlx-audio not installed"
	case ttsEngineVoicevox:
		if vvUp {
			return ttsEngineVoicevox, true, fmt.Sprintf("%s (speaker %d)", cfg.VoicevoxEndpoint, cfg.VoicevoxSpeaker)
		}
		return ttsEngineVoicevox, macSay || hasMLX || hasPiper, cfg.VoicevoxEndpoint + " (not installed)"
	case ttsEnginePiper:
		if hasPiper {
			return ttsEnginePiper, true, v.PiperBin
		}
		return ttsEnginePiper, macSay, "piper not installed"
	case ttsEngineMacSay:
		if macSay {
			return ttsEngineMacSay, true, "macOS Say (Kyoko / Tingting / Samantha)"
		}
		return ttsEngineMacSay, false, "macOS only"
	default: // auto
		if aivisReady && (hasMLX || customUp) {
			return ttsEngineAuto, true, "JA: AivisSpeech · ZH/EN: Qwen3-TTS (MLX)"
		}
		if aivisReady {
			return ttsEngineAuto, true, "JA: AivisSpeech · Other: macOS Say"
		}
		if vvUp && (hasMLX || customUp) {
			return ttsEngineAuto, true, "JA: VOICEVOX · ZH/EN: Qwen3-TTS (MLX)"
		}
		if vvUp {
			return ttsEngineAuto, true, "JA: VOICEVOX · Other: macOS Say"
		}
		if customUp {
			return "kokoro-http", true, cfg.TTSEndpoint
		}
		if hasMLX {
			return ttsEngineQwen3, true, "Auto → Qwen3-TTS (MLX)"
		}
		if hasPiper {
			return ttsEnginePiper, true, v.PiperBin
		}
		if macSay {
			return ttsEngineMacSay, true, "Auto → macOS Say"
		}
		return "none", false, ""
	}
}

func (v *LocalVoice) Status() VoiceStatus {
	cfg := v.Config()
	wsPath, hasWS := findBinary(v.WhisperServerBin)
	cliPath, hasCLI := findBinary(v.WhisperBin)
	hasWhisper := hasWS || hasCLI
	whisperDetail := wsPath
	sttEngine := "whisper-server"
	if !hasWS {
		whisperDetail = cliPath
		sttEngine = "whisper-cli"
	}

	modelID, modelPath, _ := v.activeWhisperModel()
	modelSize, hasModel := fileExistsNonEmpty(modelPath)

	_, hasPiper := findBinary(v.PiperBin)
	macSay := hasMacSay()
	mlxPath, hasMLX := v.hasMLXAudio()
	customUp := cfg.TTSEndpoint != "" && probeLocalEndpoint(cfg.TTSEndpoint)
	vvBin, hasVVBin := v.hasVoicevoxBinary()
	vvUp := probeLocalEndpoint(cfg.VoicevoxEndpoint)
	vvReady := vvUp || hasVVBin
	aivisBin, hasAivisBin := v.hasAivisBinary()
	aivisUp := probeLocalEndpoint(cfg.AivisEndpoint)
	aivisReady := aivisUp || hasAivisBin
	hasST := v.hasSmartTurn()
	hasHaru := v.hasHaru()

	asrReady := hasWhisper && hasModel
	ttsEngine, ttsReady, ttsDetail := v.resolveEffectiveTTSEngine(cfg, hasMLX, aivisReady, vvReady, customUp, hasPiper, macSay)

	_, hasBrew := findBinary("brew")
	_, hasUV := findBinary("uv")
	canAutoInstall := (runtime.GOOS == "darwin" && hasBrew) || (hasWhisper && !hasModel)
	canInstallMLX := runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" && hasUV
	canInstallVV := runtime.GOOS == "darwin"
	canInstallAivis := runtime.GOOS == "darwin"
	canInstallSmartTurn := hasUV
	canInstallHaru := runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" && hasUV

	installCmd := "brew install whisper-cpp"
	switch runtime.GOOS {
	case "linux":
		installCmd = "sudo apt install ffmpeg && # build whisper.cpp (whisper-server / whisper-cli)"
	case "windows":
		installCmd = "# install whisper.cpp (whisper-server.exe / whisper-cli.exe) in PATH"
	}

	modelLabel := "Whisper Large-v3-Turbo (JA/ZH/EN)"
	if modelID == whisperSmallModelID {
		modelLabel = "Whisper Small Model"
	}
	modelDetail := filepath.Base(modelPath)
	if hasModel {
		modelDetail = fmt.Sprintf("%s (%d MiB)", filepath.Base(modelPath), modelSize/(1024*1024))
	}

	mlxDetail := "Qwen3-TTS & Kokoro-82M (Apple Silicon MLX)"
	if hasMLX {
		mlxDetail = mlxPath
	}
	vvDetail := "GitHub Releases 独立引擎 (自动托管)"
	if vvUp {
		vvDetail = cfg.VoicevoxEndpoint + " (运行中)"
	} else if hasVVBin {
		vvDetail = vvBin + " (按需自动启动)"
	}

	aivisDetail := "Style-Bert-VITS2 日语情感拟人引擎 (自动托管)"
	if aivisUp {
		aivisDetail = cfg.AivisEndpoint + " (运行中)"
	} else if hasAivisBin {
		aivisDetail = aivisBin + " (按需自动启动)"
	}
	stDetail := "8MB ONNX 语义语气停顿检测（防想词被抢话）"
	if hasST {
		stDetail = smartTurnModelFile + " (20+ 语言已就绪)"
	}
	haruDetail := "Qwen3.5-4B 原生 133ms 全双工端到端语音模型（~10GB）"
	if hasHaru {
		haruDetail = "haru-speech-mlx (MLX 8-bit 已就绪)"
	}

	v.setupMu.Lock()
	installing := v.installing
	var prog *InstallProgress
	if installing {
		cp := v.installProg
		prog = &cp
	}
	v.setupMu.Unlock()

	components := []VoiceComponent{
		{ID: "whisper", Name: "whisper.cpp (" + sttEngine + ")", Installed: hasWhisper, Required: true, Detail: whisperDetail},
		{ID: "whisper_model", Name: modelLabel, Installed: hasModel, Required: true, Detail: modelDetail},
		{ID: "smart_turn", Name: "Smart Turn v3 (语气停顿打断模型)", Installed: hasST, Required: false, Detail: stDetail},
		{ID: "aivisspeech", Name: "AivisSpeech Engine (情感日语 TTS)", Installed: aivisReady, Required: false, Detail: aivisDetail},
		{ID: "mlx_audio", Name: "MLX-Audio (Qwen3-TTS 0.6B/1.7B · Kokoro)", Installed: hasMLX, Required: false, Detail: mlxDetail},
		{ID: "voicevox", Name: "VOICEVOX Engine (日语口语)", Installed: vvReady, Required: false, Detail: vvDetail},
		{ID: "haru", Name: "Haru-4B (原生全双工端到端 MLX)", Installed: hasHaru, Required: false, Detail: haruDetail},
		{ID: "tts", Name: "当前生效 TTS · " + ttsEngineLabel(ttsEngine), Installed: ttsReady, Required: true, Detail: ttsDetail},
	}

	ready := asrReady && ttsReady
	if cfg.VoiceMode == voiceModeHaru {
		ready = hasHaru
	}

	return VoiceStatus{
		OS:                  runtime.GOOS,
		Ready:               ready,
		ASRReady:            asrReady,
		TTSReady:            ttsReady,
		STTEngine:           sttEngine,
		TTSEngine:           ttsEngine,
		MLXAudioInstalled:   hasMLX,
		VoicevoxRunning:     vvUp,
		AivisInstalled:      aivisReady,
		SmartTurnInstalled:  hasST,
		HaruInstalled:       hasHaru,
		CanAutoInstall:      canAutoInstall,
		CanInstallMLX:       canInstallMLX,
		CanInstallVV:        canInstallVV,
		CanInstallAivis:     canInstallAivis,
		CanInstallSmartTurn: canInstallSmartTurn,
		CanInstallHaru:      canInstallHaru,
		Installing:          installing,
		InstallProgress:     prog,
		InstallCommand:      installCmd,
		Config:              cfg,
		Components:          components,
	}
}

// Setup installs missing offline voice components based on target:
// "" / "whisper": whisper-cpp + Whisper model
// "mlx-audio": isolated uv Python 3.12 venv with mlx-audio[tts,server] + misaki[ja,zh]
// "voicevox": Homebrew VOICEVOX app on macOS
func (v *LocalVoice) Setup(ctx context.Context, onProgress func(step, detail string)) error {
	return v.SetupTarget(ctx, "whisper", onProgress)
}

func (v *LocalVoice) SetupTarget(ctx context.Context, target string, onProgress func(step, detail string)) error {
	v.setupMu.Lock()
	if v.installing {
		v.setupMu.Unlock()
		return fmt.Errorf("voice component installation is already in progress")
	}
	v.installing = true
	v.installProg = InstallProgress{Target: target, Step: "start", Message: "Starting " + target + "…"}
	v.setupMu.Unlock()
	defer func() {
		v.setupMu.Lock()
		v.installing = false
		v.installProg = InstallProgress{}
		v.setupMu.Unlock()
	}()

	emit := func(step, detail string) {
		v.setupMu.Lock()
		v.installProg.Target = target
		v.installProg.Step = step
		v.installProg.Message = detail
		v.setupMu.Unlock()
		if onProgress != nil {
			onProgress(step, detail)
		}
	}

	emitDownload := func(step, label string, downloaded, total int64, speedMBps float64) {
		dlMB := float64(downloaded) / (1024 * 1024)
		totMB := float64(total) / (1024 * 1024)
		var pct float64
		var msg string
		if total > 0 {
			pct = (float64(downloaded) / float64(total)) * 100
			if pct > 100 {
				pct = 100
			}
			msg = fmt.Sprintf("%s · %.0f%% (%.0f / %.0f MB · %.1f MB/s)", label, pct, dlMB, totMB, speedMBps)
		} else {
			msg = fmt.Sprintf("%s · %.0f MB (%.1f MB/s)", label, dlMB, speedMBps)
		}
		v.setupMu.Lock()
		v.installProg = InstallProgress{
			Target:       target,
			Step:         step,
			Message:      msg,
			Percent:      pct,
			DownloadedMB: dlMB,
			TotalMB:      totMB,
			SpeedMBps:    speedMBps,
		}
		v.setupMu.Unlock()
		if onProgress != nil {
			onProgress(step, msg)
		}
	}

	switch target {
	case "mlx-audio":
		if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
			return fmt.Errorf("MLX-Audio requires Apple Silicon macOS")
		}
		uvPath, ok := findBinary("uv")
		if !ok {
			return fmt.Errorf("uv was not found in PATH; install uv first (brew install uv)")
		}
		venvDir := filepath.Join(v.CacheDir, "mlx-audio-venv")
		if err := os.MkdirAll(v.CacheDir, 0700); err != nil {
			return err
		}
		emit("mlx", "Creating isolated Python 3.12 environment via uv…")
		if err := runCommandStream(ctx, uvPath, []string{"venv", "--python", "3.12", venvDir}, func(line string) {
			emit("mlx", line)
		}); err != nil {
			return err
		}
		py := filepath.Join(venvDir, "bin", "python")
		emit("mlx", "Installing mlx-audio[tts,server] and JA/ZH/EN phonemizers…")
		if err := runCommandStream(ctx, uvPath, []string{"pip", "install", "--python", py, "mlx-audio[tts,server]", "misaki[ja,zh,en]", "spacy", "num2words", "unidic-lite", "https://github.com/explosion/spacy-models/releases/download/en_core_web_sm-3.8.0/en_core_web_sm-3.8.0-py3-none-any.whl"}, func(line string) {
			emit("mlx", line)
		}); err != nil {
			return err
		}
		uvCmd := exec.CommandContext(ctx, uvPath, "pip", "uninstall", "--python", py, "unidic")
		subprocess.Isolate(uvCmd)
		_ = uvCmd.Run()
		emit("done", "MLX-Audio (Qwen3-TTS & Kokoro-82M) installed! Select Qwen3-TTS or Kokoro and click Test Voice.")
		return nil

	case "aivisspeech":
		if runtime.GOOS != "darwin" {
			return fmt.Errorf("automatic AivisSpeech Engine installation is currently supported on macOS")
		}
		if err := v.installAivisEngine(ctx, emit, emitDownload); err != nil {
			return err
		}
		emit("aivisspeech", "Starting headless AivisSpeech Engine on "+v.Config().AivisEndpoint+"…")
		if _, err := v.ensureAivisServer(ctx, v.Config().AivisEndpoint); err != nil {
			return err
		}
		emit("done", "AivisSpeech Engine is installed and running! Click Test JA to hear it.")
		return nil

	case "smart-turn":
		return v.installSmartTurn(ctx, emit, emitDownload)

	case "haru":
		return v.installHaru(ctx, emit)

	case "voicevox":
		if runtime.GOOS != "darwin" {
			return fmt.Errorf("automatic VOICEVOX Engine installation is currently supported on macOS")
		}
		if err := v.installVoicevoxEngine(ctx, emit, emitDownload); err != nil {
			return err
		}
		emit("voicevox", "Starting headless VOICEVOX Engine on "+v.Config().VoicevoxEndpoint+"…")
		if _, err := v.ensureVoicevoxServer(ctx, v.Config().VoicevoxEndpoint); err != nil {
			return err
		}
		emit("done", "VOICEVOX Engine is installed and running! Click Test JA to hear it.")
		return nil
	}

	// Default target: whisper + selected Whisper model.
	_, hasWS := findBinary(v.WhisperServerBin)
	_, hasCLI := findBinary(v.WhisperBin)
	if !hasWS && !hasCLI {
		if runtime.GOOS != "darwin" {
			return fmt.Errorf("automatic installation is supported on macOS (Homebrew); please install whisper-server / whisper-cli manually")
		}
		brewPath, hasBrew := findBinary("brew")
		if !hasBrew {
			return fmt.Errorf("Homebrew (brew) was not found; install Homebrew first or install whisper-cpp manually")
		}
		emit("brew", "Running: brew install whisper-cpp")
		if err := runCommandStream(ctx, brewPath, []string{"install", "whisper-cpp"}, func(line string) {
			emit("brew", line)
		}); err != nil {
			return err
		}
	}

	_, modelPath, dlURL := v.activeWhisperModel()
	if _, ok := fileExistsNonEmpty(modelPath); !ok {
		emit("model", "Downloading "+filepath.Base(modelPath)+" …")
		if err := downloadModelProgress(ctx, modelPath, dlURL, func(dl, tot int64, spd float64) {
			emitDownload("model", "Downloading "+filepath.Base(modelPath), dl, tot, spd)
		}); err != nil {
			return err
		}
		emit("model", "Downloaded "+filepath.Base(modelPath))
	} else {
		emit("model", filepath.Base(modelPath)+" already cached.")
	}

	if !v.Ready() {
		return fmt.Errorf("installation finished, but required voice binaries are still not detectable")
	}
	emit("done", "Offline real-time voice engine is ready.")
	return nil
}

func (v *LocalVoice) installVoicevoxEngine(ctx context.Context, emit func(step, detail string), emitDownload func(step, label string, dl, tot int64, spd float64)) error {
	if _, ok := v.hasVoicevoxBinary(); ok {
		emit("voicevox", "VOICEVOX Engine binary already installed.")
		return nil
	}
	arch := "x64"
	if runtime.GOARCH == "arm64" {
		arch = "arm64"
	}
	prefix := fmt.Sprintf("voicevox_engine-macos-%s-", arch)
	emit("voicevox", "Checking latest VOICEVOX Engine release on GitHub…")
	type ghAsset struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	}
	var assets []ghAsset
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/VOICEVOX/voicevox_engine/releases/latest", nil)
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
		ver := "0.26.2"
		name := fmt.Sprintf("%s%s.7z.001", prefix, ver)
		assets = []ghAsset{{
			Name: name,
			URL:  fmt.Sprintf("https://github.com/VOICEVOX/voicevox_engine/releases/download/%s/%s", ver, name),
		}}
	}
	sort.Slice(assets, func(i, j int) bool { return assets[i].Name < assets[j].Name })

	tmpDir := filepath.Join(v.CacheDir, "voicevox-download")
	if err := os.MkdirAll(tmpDir, 0700); err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	var downloaded []string
	for _, a := range assets {
		dst := filepath.Join(tmpDir, a.Name)
		emit("voicevox", "Downloading "+a.Name+" …")
		if err := downloadModelProgress(ctx, dst, a.URL, func(dl, tot int64, spd float64) {
			emitDownload("voicevox", "Downloading "+a.Name, dl, tot, spd)
		}); err != nil {
			return err
		}
		downloaded = append(downloaded, dst)
	}

	destDir := filepath.Join(v.CacheDir, "voicevox-engine")
	_ = os.RemoveAll(destDir)
	if err := os.MkdirAll(destDir, 0700); err != nil {
		return err
	}

	emit("voicevox", "Extracting VOICEVOX Engine…")
	firstArchive := downloaded[0]
	if bin7z, ok := findBinary("7z"); ok {
		if err := runCommandStream(ctx, bin7z, []string{"x", "-y", "-o" + destDir, firstArchive}, func(line string) {
			if strings.HasPrefix(line, "Extracting") || strings.Contains(line, "Everything is Ok") {
				emit("voicevox", line)
			}
		}); err != nil {
			return err
		}
	} else if bin7zz, ok := findBinary("7zz"); ok {
		if err := runCommandStream(ctx, bin7zz, []string{"x", "-y", "-o" + destDir, firstArchive}, nil); err != nil {
			return err
		}
	} else if len(downloaded) == 1 {
		// macOS built-in bsdtar extracts single-volume .7z archives natively.
		single := filepath.Join(tmpDir, "voicevox.7z")
		if err := os.Rename(firstArchive, single); err != nil {
			return err
		}
		if err := runCommandStream(ctx, "/usr/bin/tar", []string{"-xf", single, "-C", destDir}, nil); err != nil {
			return err
		}
	} else {
		return fmt.Errorf("7z is required to extract multi-part VOICEVOX archive (brew install p7zip)")
	}

	runBin, ok := v.hasVoicevoxBinary()
	if !ok {
		return fmt.Errorf("extracted VOICEVOX archive did not contain the 'run' binary")
	}
	_ = os.Chmod(runBin, 0755)
	xattr := exec.Command("xattr", "-dr", "com.apple.quarantine", destDir)
	subprocess.Isolate(xattr)
	_ = xattr.Run()
	emit("voicevox", "Installed VOICEVOX Engine at "+runBin)
	return nil
}

func runCommandStream(ctx context.Context, bin string, args []string, onLine func(string)) error {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(os.Environ(), "HOMEBREW_NO_AUTO_UPDATE=1")
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	subprocess.Isolate(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	var tail []string
	scanner := bufio.NewScanner(pipe)
	scanner.Buffer(make([]byte, 4096), 256*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		tail = append(tail, line)
		if len(tail) > 10 {
			tail = tail[len(tail)-10:]
		}
		if onLine != nil {
			onLine(line)
		}
	}
	if err := cmd.Wait(); err != nil {
		if len(tail) > 0 {
			return fmt.Errorf("%s", strings.Join(tail, "\n"))
		}
		return err
	}
	return nil
}

func downloadModel(ctx context.Context, path, rawURL string) error {
	return downloadModelProgress(ctx, path, rawURL, nil)
}

func downloadModelProgress(ctx context.Context, path, rawURL string, onProgress func(downloaded, total int64, speedMBps float64)) error {
	if st, err := os.Stat(path); err == nil && st.Size() > 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	client := http.Client{Timeout: 25 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download voice model: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download voice model: HTTP %d", resp.StatusCode)
	}
	tmp := path + ".partial"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	total := resp.ContentLength
	var downloaded int64
	startTime := time.Now()
	lastReport := time.Now()
	buf := make([]byte, 64*1024)
	var copyErr error
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := f.Write(buf[:n]); wErr != nil {
				copyErr = wErr
				break
			}
			downloaded += int64(n)
			if onProgress != nil && time.Since(lastReport) >= 400*time.Millisecond {
				elapsed := time.Since(startTime).Seconds()
				speed := 0.0
				if elapsed > 0.05 {
					speed = (float64(downloaded) / (1024 * 1024)) / elapsed
				}
				onProgress(downloaded, total, speed)
				lastReport = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			copyErr = readErr
			break
		}
	}
	if onProgress != nil && copyErr == nil {
		elapsed := time.Since(startTime).Seconds()
		speed := 0.0
		if elapsed > 0.05 {
			speed = (float64(downloaded) / (1024 * 1024)) / elapsed
		}
		onProgress(downloaded, total, speed)
	}
	closeErr := f.Close()
	if copyErr != nil {
		os.Remove(tmp)
		return copyErr
	}
	if closeErr != nil {
		os.Remove(tmp)
		return closeErr
	}
	return os.Rename(tmp, path)
}

func (v *LocalVoice) stopWhisperServer() {
	v.wsMu.Lock()
	cmd := v.wsCmd
	v.wsCmd = nil
	v.wsAddr = ""
	v.wsModel = ""
	v.wsMu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}
}

func (v *LocalVoice) ensureWhisperServer(ctx context.Context, modelPath string) (string, error) {
	serverBin, ok := findBinary(v.WhisperServerBin)
	if !ok {
		return "", fmt.Errorf("whisper-server not found")
	}
	v.wsMu.Lock()
	if v.wsCmd != nil && v.wsModel == modelPath && v.wsAddr != "" {
		if conn, err := net.DialTimeout("tcp", v.wsAddr, 200*time.Millisecond); err == nil {
			_ = conn.Close()
			v.wsLastUse = time.Now()
			addr := v.wsAddr
			v.wsMu.Unlock()
			return addr, nil
		}
		if v.wsCmd.Process != nil {
			_ = v.wsCmd.Process.Kill()
		}
		v.wsCmd = nil
		v.wsAddr = ""
	}
	v.wsMu.Unlock()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	addr := fmt.Sprintf("127.0.0.1:%d", port)

	cmd := exec.Command(serverBin, "--host", "127.0.0.1", "--port", fmt.Sprint(port), "-m", modelPath, "-l", "auto", "-t", "4")
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	subprocess.Isolate(cmd)
	if err := cmd.Start(); err != nil {
		return "", err
	}

	deadline := time.Now().Add(15 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			_ = cmd.Process.Kill()
			return "", ctx.Err()
		}
		if conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond); err == nil {
			_ = conn.Close()
			ready = true
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !ready {
		_ = cmd.Process.Kill()
		return "", fmt.Errorf("whisper-server failed to start: %s", strings.TrimSpace(stderrBuf.String()))
	}

	v.wsMu.Lock()
	if v.wsCmd != nil && v.wsCmd.Process != nil {
		_ = v.wsCmd.Process.Kill()
	}
	v.wsCmd = cmd
	v.wsAddr = addr
	v.wsModel = modelPath
	v.wsLastUse = time.Now()
	v.wsMu.Unlock()

	go func(c *exec.Cmd) {
		_ = c.Wait()
		v.wsMu.Lock()
		if v.wsCmd == c {
			v.wsCmd = nil
			v.wsAddr = ""
		}
		v.wsMu.Unlock()
	}(cmd)

	return addr, nil
}

func (v *LocalVoice) ensureMLXAudioServer(ctx context.Context) (string, error) {
	pyOrBin, ok := v.hasMLXAudio()
	if !ok {
		return "", fmt.Errorf("mlx-audio is not installed")
	}
	v.mlxMu.Lock()
	if v.mlxCmd != nil && v.mlxAddr != "" {
		if conn, err := net.DialTimeout("tcp", v.mlxAddr, 200*time.Millisecond); err == nil {
			_ = conn.Close()
			addr := v.mlxAddr
			v.mlxMu.Unlock()
			return "http://" + addr + "/v1/audio/speech", nil
		}
		if v.mlxCmd.Process != nil {
			_ = v.mlxCmd.Process.Kill()
		}
		v.mlxCmd = nil
		v.mlxAddr = ""
	}
	v.mlxMu.Unlock()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	addr := fmt.Sprintf("127.0.0.1:%d", port)

	var cmd *exec.Cmd
	if strings.HasSuffix(pyOrBin, "mlx_audio.server") {
		cmd = exec.Command(pyOrBin, "--host", "127.0.0.1", "--port", fmt.Sprint(port))
	} else {
		cmd = exec.Command(pyOrBin, "-m", "mlx_audio.server", "--host", "127.0.0.1", "--port", fmt.Sprint(port))
	}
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
		if conn, err := net.DialTimeout("tcp", addr, 250*time.Millisecond); err == nil {
			_ = conn.Close()
			ready = true
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if !ready {
		_ = cmd.Process.Kill()
		return "", fmt.Errorf("mlx_audio.server failed to start: %s", strings.TrimSpace(stderrBuf.String()))
	}

	v.mlxMu.Lock()
	if v.mlxCmd != nil && v.mlxCmd.Process != nil {
		_ = v.mlxCmd.Process.Kill()
	}
	v.mlxCmd = cmd
	v.mlxAddr = addr
	v.mlxMu.Unlock()

	go func(c *exec.Cmd) {
		_ = c.Wait()
		v.mlxMu.Lock()
		if v.mlxCmd == c {
			v.mlxCmd = nil
			v.mlxAddr = ""
		}
		v.mlxMu.Unlock()
	}(cmd)

	return "http://" + addr + "/v1/audio/speech", nil
}

var whisperArtifactRE = regexp.MustCompile(`(?i)(\[[^\]]*blank_audio[^\]]*\]|\[[^\]]*silence[^\]]*\]|\[[^\]]*music[^\]]*\]|\([^)]*music[^)]*\)|\[音乐\]|\[静音\]|（音楽）|\[拍手\])`)

func cleanWhisperTranscript(raw string) string {
	cleaned := whisperArtifactRE.ReplaceAllString(raw, " ")
	return strings.TrimSpace(strings.Join(strings.Fields(cleaned), " "))
}

func isWAVData(data []byte) bool {
	return len(data) >= 12 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WAVE"
}

func normalizeWhisperLang(lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "ja", "ja-jp":
		return "ja"
	case "zh", "zh-cn":
		return "zh"
	case "en", "en-us":
		return "en"
	default:
		return "auto"
	}
}

func (v *LocalVoice) Transcribe(ctx context.Context, audio []byte, mime string) (string, error) {
	return v.TranscribeLang(ctx, audio, mime, "auto")
}

func (v *LocalVoice) TranscribeLang(ctx context.Context, audio []byte, _ string, lang string) (string, error) {
	_, modelPath, dlURL := v.activeWhisperModel()
	if _, ok := fileExistsNonEmpty(modelPath); !ok {
		if err := downloadModel(ctx, modelPath, dlURL); err != nil {
			return "", err
		}
	}

	wavBytes := audio
	if !isWAVData(audio) {
		ffmpegPath, ok := findBinary(v.FFmpegBin)
		if !ok {
			return "", fmt.Errorf("ffmpeg binary %q not found", v.FFmpegBin)
		}
		input, err := os.CreateTemp("", "hoshi-voice-*.webm")
		if err != nil {
			return "", err
		}
		defer os.Remove(input.Name())
		if _, err = input.Write(audio); err != nil {
			input.Close()
			return "", err
		}
		if err = input.Close(); err != nil {
			return "", err
		}
		wavPath := input.Name() + ".wav"
		defer os.Remove(wavPath)
		ffmpeg := exec.CommandContext(ctx, ffmpegPath, "-nostdin", "-v", "error", "-y", "-i", input.Name(), "-ar", "16000", "-ac", "1", wavPath)
		subprocess.Isolate(ffmpeg)
		if out, err := ffmpeg.CombinedOutput(); err != nil {
			return "", fmt.Errorf("convert recorded audio: %s", strings.TrimSpace(string(out)))
		}
		var errRead error
		wavBytes, errRead = os.ReadFile(wavPath)
		if errRead != nil {
			return "", errRead
		}
	}

	wLang := normalizeWhisperLang(lang)

	if addr, err := v.ensureWhisperServer(ctx, modelPath); err == nil {
		if text, infErr := transcribeViaWhisperServer(ctx, addr, wavBytes, wLang); infErr == nil {
			return cleanWhisperTranscript(text), nil
		}
	}

	whisperPath, ok := findBinary(v.WhisperBin)
	if !ok {
		return "", fmt.Errorf("whisper.cpp binary (%q / %q) not found", v.WhisperServerBin, v.WhisperBin)
	}
	wavFile, err := os.CreateTemp("", "hoshi-voice-*.wav")
	if err != nil {
		return "", err
	}
	defer os.Remove(wavFile.Name())
	if _, err = wavFile.Write(wavBytes); err != nil {
		wavFile.Close()
		return "", err
	}
	if err = wavFile.Close(); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, whisperPath, "-m", modelPath, "-f", wavFile.Name(), "-l", wLang, "-nt", "-np", "-t", "4")
	subprocess.Isolate(cmd)
	var diagnostics bytes.Buffer
	cmd.Stderr = &diagnostics
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("whisper.cpp: %s", strings.TrimSpace(diagnostics.String()))
	}
	return cleanWhisperTranscript(string(out)), nil
}

func transcribeViaWhisperServer(ctx context.Context, addr string, wav []byte, lang string) (string, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", "speech.wav")
	if err != nil {
		return "", err
	}
	if _, err := part.Write(wav); err != nil {
		return "", err
	}
	_ = mw.WriteField("response_format", "json")
	_ = mw.WriteField("temperature", "0.0")
	if lang == "" {
		lang = "auto"
	}
	_ = mw.WriteField("language", lang)
	switch lang {
	case "zh":
		_ = mw.WriteField("prompt", "以下是普通话简体中文对话。")
	case "ja":
		_ = mw.WriteField("prompt", "以下は自然な日本語の会話です。")
	}
	if err := mw.Close(); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/inference", &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := (&http.Client{Timeout: 60 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("whisper-server HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var parsed struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return "", err
	}
	return parsed.Text, nil
}

var (
	codeFenceRE  = regexp.MustCompile("(?s)```.*?```")
	inlineCodeRE = regexp.MustCompile("`([^`]+)`")
	mdImageRE    = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	mdLinkRE     = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	mdPunctRE    = regexp.MustCompile(`[#>*_~|]+`)
)

func cleanForSpeech(text string) string {
	s := codeFenceRE.ReplaceAllString(text, " ")
	s = mdImageRE.ReplaceAllString(s, " ")
	s = mdLinkRE.ReplaceAllString(s, "$1")
	s = inlineCodeRE.ReplaceAllString(s, "$1")
	s = mdPunctRE.ReplaceAllString(s, " ")
	return strings.TrimSpace(strings.Join(strings.Fields(s), " "))
}

// detectSentenceLang inspects script runes so mixed-language replies pick the
// right TTS voice per sentence.
func detectSentenceLang(text, fallback string) string {
	var kana, han, latin int
	for _, r := range text {
		switch {
		case (r >= 0x3040 && r <= 0x309F) || (r >= 0x30A0 && r <= 0x30FF):
			kana++
		case (r >= 0x4E00 && r <= 0x9FFF) || (r >= 0x3400 && r <= 0x4DBF):
			han++
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			latin++
		}
	}
	if kana > 0 {
		return "ja"
	}
	if han > 0 {
		if strings.HasPrefix(strings.ToLower(fallback), "ja") && han <= 4 {
			return "ja"
		}
		return "zh"
	}
	if latin > 0 {
		return "en"
	}
	return fallback
}

func (v *LocalVoice) Speak(ctx context.Context, text string) ([]byte, string, error) {
	return v.SpeakLang(ctx, text, "")
}

func (v *LocalVoice) SpeakLang(ctx context.Context, text, lang string) ([]byte, string, error) {
	data, mime, _, err := v.SpeakLangDetailed(ctx, text, lang)
	return data, mime, err
}

func resolveMLXModel(configuredModel, preset string) string {
	m := strings.TrimSpace(configuredModel)
	switch strings.ToLower(m) {
	case "", "auto", "kokoro", "kokoro-82m":
		switch preset {
		case ttsEngineKokoro:
			return defaultKokoroTTSModel
		case ttsEngineQwen317B:
			return defaultQwen3TTS17BModel
		default:
			return defaultQwen3TTSModel
		}
	case "qwen3", "qwen3-tts":
		return defaultQwen3TTSModel
	case "qwen3-1.7b", "qwen3-tts-1.7b":
		return defaultQwen3TTS17BModel
	default:
		return m
	}
}

func (v *LocalVoice) SpeakLangDetailed(ctx context.Context, text, lang string) ([]byte, string, string, error) {
	text = cleanForSpeech(text)
	if text == "" {
		return nil, "", "", fmt.Errorf("empty text")
	}
	effectiveLang := detectSentenceLang(text, lang)
	cfg := v.Config()

	type candidate struct {
		name string
		fn   func() ([]byte, string, error)
	}

	tryAivis := candidate{"AivisSpeech", func() ([]byte, string, error) {
		if effectiveLang != "ja" {
			return nil, "", fmt.Errorf("AivisSpeech supports Japanese sentences only")
		}
		ep, err := v.ensureAivisServer(ctx, cfg.AivisEndpoint)
		if err != nil {
			return nil, "", err
		}
		speaker := v.resolveAivisSpeaker(ctx, ep, cfg.AivisSpeaker)
		return speakVoicevox(ctx, ep, speaker, text)
	}}

	tryVoicevox := candidate{"VOICEVOX", func() ([]byte, string, error) {
		if effectiveLang != "ja" {
			return nil, "", fmt.Errorf("voicevox supports Japanese sentences only")
		}
		ep, err := v.ensureVoicevoxServer(ctx, cfg.VoicevoxEndpoint)
		if err != nil {
			return nil, "", err
		}
		return speakVoicevox(ctx, ep, cfg.VoicevoxSpeaker, text)
	}}

	makeMLX := func(preset string) candidate {
		label := ttsEngineLabel(preset)
		return candidate{label, func() ([]byte, string, error) {
			endpoint := cfg.TTSEndpoint
			if endpoint == "" {
				var err error
				endpoint, err = v.ensureMLXAudioServer(ctx)
				if err != nil {
					return nil, "", err
				}
			}
			model := resolveMLXModel(cfg.TTSModel, preset)
			return speakLocalOpenAITTS(ctx, endpoint, model, cfg.TTSVoice, preset, text, effectiveLang)
		}}
	}

	tryPiper := candidate{"Piper", func() ([]byte, string, error) {
		piperPath, ok := findBinary(v.PiperBin)
		if !ok {
			return nil, "", fmt.Errorf("piper not found")
		}
		if err := downloadModel(ctx, v.PiperModel, piperModelURL); err != nil {
			return nil, "", err
		}
		if err := downloadModel(ctx, v.PiperConfig, piperConfigURL); err != nil {
			return nil, "", err
		}
		f, err := os.CreateTemp("", "hoshi-voice-*.wav")
		if err != nil {
			return nil, "", err
		}
		path := f.Name()
		f.Close()
		defer os.Remove(path)
		cmd := exec.CommandContext(ctx, piperPath, "-m", v.PiperModel, "-c", v.PiperConfig, "-f", path)
		subprocess.Isolate(cmd)
		cmd.Stdin = strings.NewReader(text)
		if out, err := cmd.CombinedOutput(); err != nil {
			return nil, "", fmt.Errorf("piper: %s", strings.TrimSpace(string(out)))
		}
		data, err := os.ReadFile(path)
		return data, "audio/wav", err
	}}

	trySay := candidate{"macOS Say", func() ([]byte, string, error) {
		if !hasMacSay() {
			return nil, "", fmt.Errorf("macOS say unavailable")
		}
		return speakMacSay(ctx, text, effectiveLang)
	}}

	var chain []candidate
	switch cfg.TTSEngine {
	case ttsEngineAivis:
		chain = []candidate{tryAivis, makeMLX(ttsEngineQwen3), tryPiper, trySay}
	case ttsEngineQwen317B:
		chain = []candidate{makeMLX(ttsEngineQwen317B), makeMLX(ttsEngineQwen3), tryPiper, trySay}
	case ttsEngineQwen3:
		chain = []candidate{makeMLX(ttsEngineQwen3), tryPiper, trySay}
	case ttsEngineKokoro:
		chain = []candidate{makeMLX(ttsEngineKokoro), tryPiper, trySay}
	case ttsEngineVoicevox:
		chain = []candidate{tryVoicevox, makeMLX(ttsEngineQwen3), tryPiper, trySay}
	case ttsEnginePiper:
		chain = []candidate{tryPiper, trySay}
	case ttsEngineMacSay:
		chain = []candidate{trySay}
	default:
		chain = []candidate{tryAivis, tryVoicevox, makeMLX(ttsEngineQwen3), tryPiper, trySay}
	}

	var firstErr error
	for i, c := range chain {
		data, mime, err := c.fn()
		if err == nil && len(data) > 0 {
			used := c.name
			if i > 0 && firstErr != nil {
				used += " (fallback: " + firstErr.Error() + ")"
			}
			return data, mime, used, nil
		}
		if i == 0 && err != nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		return nil, "", "", firstErr
	}
	return nil, "", "", fmt.Errorf("no local TTS engine is available")
}

func speakVoicevox(ctx context.Context, endpoint string, speaker int, text string) ([]byte, string, error) {
	if !isLoopbackURL(endpoint) {
		return nil, "", fmt.Errorf("VOICEVOX endpoint must be loopback")
	}
	base := strings.TrimRight(endpoint, "/")
	client := &http.Client{Timeout: 30 * time.Second}

	qURL := fmt.Sprintf("%s/audio_query?text=%s&speaker=%d", base, url.QueryEscape(text), speaker)
	qReq, err := http.NewRequestWithContext(ctx, http.MethodPost, qURL, nil)
	if err != nil {
		return nil, "", err
	}
	qResp, err := client.Do(qReq)
	if err != nil {
		return nil, "", err
	}
	queryJSON, qReadErr := io.ReadAll(io.LimitReader(qResp.Body, 4<<20))
	qResp.Body.Close()
	if qReadErr != nil || qResp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("VOICEVOX audio_query HTTP %d", qResp.StatusCode)
	}

	sURL := fmt.Sprintf("%s/synthesis?speaker=%d", base, speaker)
	sReq, err := http.NewRequestWithContext(ctx, http.MethodPost, sURL, bytes.NewReader(queryJSON))
	if err != nil {
		return nil, "", err
	}
	sReq.Header.Set("Content-Type", "application/json")
	sResp, err := client.Do(sReq)
	if err != nil {
		return nil, "", err
	}
	defer sResp.Body.Close()
	if sResp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("VOICEVOX synthesis HTTP %d", sResp.StatusCode)
	}
	wav, err := io.ReadAll(io.LimitReader(sResp.Body, maxVoiceAudio))
	if err != nil || len(wav) == 0 {
		return nil, "", fmt.Errorf("empty audio from VOICEVOX")
	}
	return wav, "audio/wav", nil
}

func ttsVoiceForPreset(configuredVoice, preset, lang string) string {
	if configuredVoice != "" && !strings.EqualFold(configuredVoice, "auto") {
		return configuredVoice
	}
	if preset == ttsEngineQwen3 || preset == ttsEngineQwen317B {
		switch strings.ToLower(strings.TrimSpace(lang)) {
		case "ja", "ja-jp":
			return "Ono_Anna"
		case "zh", "zh-cn":
			return "Vivian"
		default:
			return "Ryan"
		}
	}
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "ja", "ja-jp":
		return "jf_alpha"
	case "zh", "zh-cn":
		return "zf_xiaobei"
	default:
		return "af_heart"
	}
}

func kokoroLangCode(lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "ja", "ja-jp":
		return "j"
	case "zh", "zh-cn":
		return "z"
	default:
		return "a"
	}
}

func speakLocalOpenAITTS(ctx context.Context, endpoint, model, configuredVoice, preset, text, lang string) ([]byte, string, error) {
	if !isLoopbackURL(endpoint) {
		return nil, "", fmt.Errorf("local TTS endpoint must be loopback")
	}
	payload := map[string]any{
		"model":           model,
		"input":           text,
		"voice":           ttsVoiceForPreset(configuredVoice, preset, lang),
		"response_format": "wav",
	}
	if preset == ttsEngineKokoro || strings.Contains(strings.ToLower(model), "kokoro") {
		payload["lang_code"] = kokoroLangCode(lang)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 120 * time.Second}).Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, "", fmt.Errorf("local TTS HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxVoiceAudio))
	if err != nil || len(data) == 0 {
		return nil, "", fmt.Errorf("empty audio from local TTS")
	}
	ct := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	if !validAudioType(ct) {
		ct = "audio/wav"
	}
	return data, ct, nil
}

func selectMacSayVoice(ctx context.Context, sayBin, lang string) string {
	locale := ""
	preferred := []string(nil)
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "zh", "zh-cn":
		locale = "zh_CN"
		preferred = []string{"Tingting", "Ting-Ting", "Meijia", "Sinji"}
	case "ja", "ja-jp":
		locale = "ja_JP"
		preferred = []string{"Kyoko", "O-ren", "Hattori"}
	case "en", "en-us":
		locale = "en_US"
		preferred = []string{"Samantha", "Alex", "Daniel", "Ava"}
	default:
		return ""
	}
	say := exec.CommandContext(ctx, sayBin, "-v", "?")
	subprocess.Isolate(say)
	out, err := say.Output()
	if err != nil {
		return ""
	}
	var enhanced, standard, fallback string
	for _, line := range strings.Split(string(out), "\n") {
		idx := strings.Index(line, locale)
		if idx <= 0 {
			continue
		}
		name := strings.TrimSpace(line[:idx])
		if name == "" {
			continue
		}
		lower := strings.ToLower(name)
		isHighQuality := strings.Contains(lower, "premium") || strings.Contains(lower, "enhanced") || strings.Contains(name, "拡張") || strings.Contains(name, "プレミアム") || strings.Contains(name, "优化")
		for _, want := range preferred {
			if strings.EqualFold(name, want) || strings.HasPrefix(name, want+" ") || strings.HasPrefix(name, want+"(") {
				if isHighQuality {
					return name
				}
				if standard == "" {
					standard = name
				}
			}
		}
		if isHighQuality && enhanced == "" {
			enhanced = name
		}
		if fallback == "" {
			fallback = name
		}
	}
	if enhanced != "" {
		return enhanced
	}
	if standard != "" {
		return standard
	}
	return fallback
}

func speakMacSay(ctx context.Context, text, lang string) ([]byte, string, error) {
	sayBin, ok := findBinary("say")
	if !ok {
		return nil, "", fmt.Errorf("say binary not found")
	}
	convBin, ok := findBinary("afconvert")
	if !ok {
		return nil, "", fmt.Errorf("afconvert binary not found")
	}
	aiff, err := os.CreateTemp("", "hoshi-say-*.aiff")
	if err != nil {
		return nil, "", err
	}
	aiffPath := aiff.Name()
	aiff.Close()
	defer os.Remove(aiffPath)
	wavPath := aiffPath + ".wav"
	defer os.Remove(wavPath)
	args := []string{}
	if voice := selectMacSayVoice(ctx, sayBin, lang); voice != "" {
		args = append(args, "-v", voice)
	}
	args = append(args, "-o", aiffPath, text)
	say := exec.CommandContext(ctx, sayBin, args...)
	subprocess.Isolate(say)
	if out, err := say.CombinedOutput(); err != nil {
		return nil, "", fmt.Errorf("say: %s", strings.TrimSpace(string(out)))
	}
	convert := exec.CommandContext(ctx, convBin, "-f", "WAVE", "-d", "LEI16", aiffPath, wavPath)
	subprocess.Isolate(convert)
	if out, err := convert.CombinedOutput(); err != nil {
		return nil, "", fmt.Errorf("afconvert: %s", strings.TrimSpace(string(out)))
	}
	data, err := os.ReadFile(wavPath)
	return data, "audio/wav", err
}
