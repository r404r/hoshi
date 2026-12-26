package webchat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/iamcheyan/hoshi/internal/store"
)

const maxVoiceAudio = 24 << 20

// SpeechToText is the local ASR boundary used by voice sessions.
type SpeechToText interface {
	Transcribe(context.Context, []byte, string) (string, error)
}

// TextToSpeech is the local TTS boundary. Implementations should return audio
// encoded as audio/mpeg, audio/wav, or audio/ogg.
type TextToSpeech interface {
	Speak(context.Context, string) ([]byte, string, error)
}

type voiceExchange struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type voiceReadiness interface {
	Ready() bool
}

type voiceStatusProvider interface {
	Status() VoiceStatus
}

type voiceInstaller interface {
	Setup(context.Context, func(step, detail string)) error
}

type voiceTargetInstaller interface {
	SetupTarget(context.Context, string, func(step, detail string)) error
}

type languageSpeechToText interface {
	TranscribeLang(context.Context, []byte, string, string) (string, error)
}

type voiceConfigStore interface {
	UpdateConfig(VoiceConfig) (VoiceConfig, error)
}

type detailedTextToSpeech interface {
	SpeakLangDetailed(context.Context, string, string) ([]byte, string, string, error)
}

type languageTextToSpeech interface {
	SpeakLang(context.Context, string, string) ([]byte, string, error)
}

func (s *Server) voiceModeAvailable() bool {
	if s.ASR == nil || s.TTS == nil {
		return false
	}
	if checker, ok := s.ASR.(voiceReadiness); ok && !checker.Ready() {
		return false
	}
	if checker, ok := s.TTS.(voiceReadiness); ok && !checker.Ready() {
		return false
	}
	return true
}

func (s *Server) voiceStatusSnapshot() VoiceStatus {
	if provider, ok := s.ASR.(voiceStatusProvider); ok {
		return provider.Status()
	}
	if provider, ok := s.TTS.(voiceStatusProvider); ok {
		return provider.Status()
	}
	ready := s.voiceModeAvailable()
	return VoiceStatus{
		Ready:    ready,
		ASRReady: s.ASR != nil && ready,
		TTSReady: s.TTS != nil && ready,
	}
}

func (s *Server) voiceStatus(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, s.voiceStatusSnapshot())
}

func (s *Server) voiceUpdateConfig(w http.ResponseWriter, r *http.Request) {
	cfgStore, ok := s.ASR.(voiceConfigStore)
	if !ok {
		cfgStore, ok = s.TTS.(voiceConfigStore)
	}
	if !ok {
		writeError(w, http.StatusNotImplemented, "Voice configuration is unavailable")
		return
	}
	var req VoiceConfig
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req) != nil {
		writeError(w, http.StatusBadRequest, "Invalid voice configuration")
		return
	}
	if _, err := cfgStore.UpdateConfig(req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, s.voiceStatusSnapshot())
}

func (s *Server) transcribeAudio(ctx context.Context, audio []byte, mime, lang string) (string, error) {
	if langASR, ok := s.ASR.(languageSpeechToText); ok {
		return langASR.TranscribeLang(ctx, audio, mime, lang)
	}
	return s.ASR.Transcribe(ctx, audio, mime)
}

func (s *Server) voiceSetup(w http.ResponseWriter, r *http.Request) {
	installer, ok := s.ASR.(voiceInstaller)
	if !ok {
		installer, ok = s.TTS.(voiceInstaller)
	}
	if !ok {
		writeError(w, http.StatusNotImplemented, "Voice installer is unavailable")
		return
	}
	target := strings.TrimSpace(r.URL.Query().Get("target"))
	if target == "" {
		target = "whisper"
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	flusher, canFlush := w.(http.Flusher)
	if !canFlush {
		writeError(w, http.StatusInternalServerError, "Streaming is unavailable")
		return
	}
	sendEvent := func(event string, payload any) {
		data, _ := json.Marshal(payload)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
		flusher.Flush()
	}
	sendEvent("progress", map[string]string{"step": "start", "detail": "Starting setup (" + target + ")…"})
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Minute)
	defer cancel()
	var err error
	if targeted, hasTarget := installer.(voiceTargetInstaller); hasTarget {
		err = targeted.SetupTarget(ctx, target, func(step, detail string) {
			snap := s.voiceStatusSnapshot()
			sendEvent("progress", map[string]any{"step": step, "detail": detail, "progress": snap.InstallProgress})
		})
	} else {
		err = installer.Setup(ctx, func(step, detail string) {
			snap := s.voiceStatusSnapshot()
			sendEvent("progress", map[string]any{"step": step, "detail": detail, "progress": snap.InstallProgress})
		})
	}
	if err != nil {
		sendEvent("error", map[string]any{"error": err.Error(), "status": s.voiceStatusSnapshot()})
		return
	}
	sendEvent("done", map[string]any{"status": s.voiceStatusSnapshot()})
}

func (s *Server) voicePreview(w http.ResponseWriter, r *http.Request) {
	if s.TTS == nil {
		writeError(w, http.StatusNotImplemented, "TTS engine is unavailable")
		return
	}
	var req struct {
		Lang string `json:"lang"`
		Text string `json:"text"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req)
	lang := req.Lang
	if lang == "" {
		lang = "ja"
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		switch strings.ToLower(lang) {
		case "zh", "zh-cn":
			text = "你好！这是本地离线神经网络语音的试听效果，听起来是不是更自然了呢？"
		case "en", "en-us":
			text = "Hi there! This is a preview of your local offline neural voice."
		default:
			text = "こんにちは！ローカル音声のテストです。今日も一緒に日本語を練習しましょう。"
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	var data []byte
	var mediaType, usedEngine string
	var err error
	if detailed, ok := s.TTS.(detailedTextToSpeech); ok {
		data, mediaType, usedEngine, err = detailed.SpeakLangDetailed(ctx, text, lang)
	} else {
		data, mediaType, err = s.speakText(ctx, text, lang)
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if usedEngine != "" {
		w.Header().Set("X-Hoshi-TTS-Engine", usedEngine)
	}
	writeAudio(w, data, mediaType)
}

func (s *Server) speakText(ctx context.Context, text, lang string) ([]byte, string, error) {
	if langTTS, ok := s.TTS.(languageTextToSpeech); ok {
		return langTTS.SpeakLang(ctx, text, lang)
	}
	return s.TTS.Speak(ctx, text)
}

func voiceGreetingText(lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "en", "en-us":
		return "Hi, I'm here. What would you like to talk about?"
	case "ja", "ja-jp":
		return "こんにちは。何かお手伝いできることはありますか？"
	default:
		return "你好，我在。今天想聊些什么？"
	}
}

func (s *Server) voiceGreeting(w http.ResponseWriter, r *http.Request) {
	if !s.voiceModeAvailable() {
		writeError(w, http.StatusNotImplemented, "本机语音识别/合成服务尚未配置")
		return
	}
	lang := r.URL.Query().Get("lang")
	if lang == "" {
		lang = s.Language
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	data, mediaType, err := s.speakText(ctx, voiceGreetingText(lang), lang)
	if err != nil {
		writeError(w, http.StatusBadGateway, "语音开场生成失败")
		return
	}
	writeAudio(w, data, mediaType)
}

func (s *Server) voiceTurn(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.PathValue("id"), "pi-") {
		writeError(w, http.StatusForbidden, "Pi sessions are read-only")
		return
	}
	if !s.voiceModeAvailable() {
		writeError(w, http.StatusNotImplemented, "本机语音识别/合成服务尚未配置")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxVoiceAudio+4096)
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "音频数据无效或过大")
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, header, err := r.FormFile("audio")
	if err != nil {
		writeError(w, http.StatusBadRequest, "缺少录音音频")
		return
	}
	defer file.Close()
	if header.Size > maxVoiceAudio {
		writeError(w, http.StatusRequestEntityTooLarge, "录音不能超过 24 MiB")
		return
	}
	mime := header.Header.Get("Content-Type")
	if !strings.HasPrefix(mime, "audio/") && mime != "application/octet-stream" {
		writeError(w, http.StatusBadRequest, "仅支持浏览器录制的音频")
		return
	}
	audioData, err := io.ReadAll(io.LimitReader(file, maxVoiceAudio+1))
	if err != nil || len(audioData) == 0 || len(audioData) > maxVoiceAudio {
		writeError(w, http.StatusBadRequest, "录音为空或超过大小限制")
		return
	}
	session, unlock := s.lockConversation(w, r.PathValue("id"))
	if unlock == nil {
		return
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	lang := r.FormValue("lang")
	if lang == "" {
		lang = s.Language
	}
	transcript, err := s.transcribeAudio(ctx, audioData, mime, lang)
	if err != nil {
		writeError(w, http.StatusBadGateway, "本地语音识别失败")
		return
	}
	transcript = strings.TrimSpace(transcript)
	if !utf8.ValidString(transcript) || len(transcript) > maxUpload {
		writeError(w, http.StatusBadGateway, "语音识别结果无效")
		return
	}
	if transcript == "" {
		writeError(w, http.StatusUnprocessableEntity, "没有识别到语音内容")
		return
	}
	if session.Model == "" {
		session.Model = s.Model
	}
	if session.Pi != nil && !store.IsHoshiPiSession(session.Pi) {
		writeError(w, 403, "Pi sessions are read-only")
		return
	}
	backend, request, piConversation := s.conversationRequest(session, transcript, nil)
	if piConversation != nil {
		if _, err := piConversation.CompactIfNeeded(ctx, request); err != nil {
			writeError(w, http.StatusBadGateway, "Could not prepare session context")
			return
		}
	}
	var answer strings.Builder
	persistRetry := request.OnRetry
	request.OnRetry = func(attempt, limit int, delay time.Duration) error {
		answer.Reset()
		if persistRetry != nil {
			return persistRetry(attempt, limit, delay)
		}
		return nil
	}
	request.OnContextRetry = func() error {
		answer.Reset()
		return nil
	}
	result := backend.Send(ctx, request, func(chunk string) { answer.WriteString(chunk) })
	if result.Err != nil {
		writeError(w, http.StatusBadGateway, "本地对话模型请求失败")
		return
	}
	if result.Text == "" {
		result.Text = answer.String()
	}
	if result.Text == "" || !utf8.ValidString(result.Text) {
		writeError(w, http.StatusBadGateway, "模型回复无效")
		return
	}
	if session.Name == "New chat" {
		session.Name = firstRunes(transcript, 48)
		if err := s.History.State(&session); err != nil {
			writeError(w, http.StatusInternalServerError, "语音会话名称保存失败")
			return
		}
	}
	turn := store.Turn{Model: session.Model, User: transcript, Assistant: result.Text, Usage: result.Usage, Status: "complete"}
	if session.Pi == nil {
		if err := s.History.SaveTurn(&session, turn, nil); err != nil {
			writeError(w, http.StatusInternalServerError, "语音对话保存失败")
			return
		}
	}
	speech, mediaType, err := s.speakText(ctx, result.Text, lang)
	if err != nil {
		writeError(w, http.StatusBadGateway, "回复语音合成失败")
		return
	}
	key := fmt.Sprintf("%s-%d", session.ID, time.Now().UnixNano())
	s.voiceAudio.Store(key, audioAsset{data: speech, mediaType: mediaType})
	time.AfterFunc(10*time.Minute, func() { s.voiceAudio.Delete(key) })
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"transcript": transcript, "assistant": result.Text, "audio": "/api/voice/audio/" + key, "media_type": mediaType})
}

type audioAsset struct {
	data      []byte
	mediaType string
}

func (s *Server) voiceAudioFile(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	asset, ok := s.voiceAudio.Load(key)
	if !ok {
		http.NotFound(w, r)
		return
	}
	value := asset.(audioAsset)
	writeAudio(w, value.data, value.mediaType)
}

func writeAudio(w http.ResponseWriter, data []byte, mediaType string) {
	if len(data) == 0 || len(data) > maxVoiceAudio || !validAudioType(mediaType) {
		writeError(w, http.StatusBadGateway, "语音合成返回了无效音频")
		return
	}
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", fmt.Sprint(len(data)))
	_, _ = io.Copy(w, bytes.NewReader(data))
}

func validAudioType(value string) bool {
	return value == "audio/mpeg" || value == "audio/wav" || value == "audio/ogg" || value == "audio/webm"
}

var errVoiceUnavailable = errors.New("local voice provider unavailable")
