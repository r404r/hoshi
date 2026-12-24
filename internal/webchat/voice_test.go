package webchat

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/store"
)

type fakeASR struct {
	text string
	err  error
}

func (f fakeASR) Transcribe(context.Context, []byte, string) (string, error) { return f.text, f.err }

type fakeTTS struct{ err error }

func (f fakeTTS) Speak(context.Context, string) ([]byte, string, error) {
	if f.err != nil {
		return nil, "", f.err
	}
	return []byte("RIFFfake"), "audio/wav", nil
}

func TestVoiceTurnWritesRecognizedExchangeToNormalHistory(t *testing.T) {
	history := store.Store{Root: t.TempDir(), Enabled: true}
	backend := backendFunc(func(_ context.Context, req chat.Request, onText func(string)) chat.Result {
		if req.Text != "请帮我总结" || len(req.Tools) != 0 {
			t.Errorf("unexpected chat request: %+v", req)
		}
		onText("这是语音回答")
		return chat.Result{Text: "这是语音回答", Usage: &chat.Usage{InputTokens: 7, OutputTokens: 5}}
	})
	s := &Server{History: history, Backend: backend, Model: "local:test", ASR: fakeASR{text: "请帮我总结"}, TTS: fakeTTS{}}
	created := httptest.NewRecorder()
	s.Handler().ServeHTTP(created, httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/sessions", nil))
	var session sessionView
	if err := json.Unmarshal(created.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	body := new(bytes.Buffer)
	form := multipart.NewWriter(body)
	part, err := form.CreateFormFile("audio", "clip.webm")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("fake audio"))
	_ = form.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/sessions/"+session.ID+"/voice", body)
	req.Host = "127.0.0.1"
	req.Header.Set("Content-Type", form.FormDataContentType())
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, req)
	if response.Code != http.StatusOK {
		t.Fatalf("voice turn returned %d: %s", response.Code, response.Body.String())
	}
	var result struct {
		Transcript string `json:"transcript"`
		Assistant  string `json:"assistant"`
		Audio      string `json:"audio"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Transcript != "请帮我总结" || result.Assistant != "这是语音回答" || !strings.HasPrefix(result.Audio, "/api/voice/audio/") {
		t.Fatalf("unexpected voice result: %+v", result)
	}
	loaded, err := history.Load(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Turns) != 1 || loaded.Turns[0].User != "请帮我总结" || loaded.Turns[0].Assistant != "这是语音回答" {
		t.Fatalf("voice exchange missing from normal history: %+v", loaded.Turns)
	}
}

func TestVoiceEndpointsReportUnavailableProvidersAndRejectBadAudio(t *testing.T) {
	s := &Server{History: store.Store{Root: t.TempDir(), Enabled: true}}
	recorder := httptest.NewRecorder()
	s.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/voice/greeting", nil))
	if recorder.Code != http.StatusNotImplemented {
		t.Fatalf("greeting status %d", recorder.Code)
	}
	s.ASR = fakeASR{text: "ok"}
	s.TTS = fakeTTS{}
	body := new(bytes.Buffer)
	form := multipart.NewWriter(body)
	_, _ = form.CreateFormField("noise")
	_ = form.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/sessions/00000000000000000000000000000000/voice", body)
	req.Host = "127.0.0.1"
	req.Header.Set("Content-Type", form.FormDataContentType())
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, req)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("missing audio status %d: %s", response.Code, response.Body.String())
	}
}

func TestVoiceStatusAndSpeechCleaning(t *testing.T) {
	v := &LocalVoice{
		CacheDir:         t.TempDir(),
		WhisperServerBin: "definitely-missing-whisper-server",
		WhisperBin:       "definitely-missing-whisper-bin",
		WhisperModel:     filepath.Join(t.TempDir(), "ggml-small.bin"),
		PiperBin:         "definitely-missing-piper-bin",
		FFmpegBin:        "definitely-missing-ffmpeg-bin",
	}
	s := &Server{History: store.Store{Root: t.TempDir(), Enabled: true}, ASR: v, TTS: v}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/voice/status", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status endpoint returned %d: %s", w.Code, w.Body.String())
	}
	var got VoiceStatus
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Ready || got.ASRReady || len(got.Components) != 8 || got.InstallCommand == "" {
		t.Fatalf("unexpected voice status: %+v", got)
	}
	// PATCH /api/voice/config rejects non-loopback TTS endpoints and accepts loopback + engine modes.
	bad := httptest.NewRecorder()
	badReq := httptest.NewRequest(http.MethodPatch, "http://127.0.0.1/api/voice/config", strings.NewReader(`{"tts_endpoint":"https://evil.example/v1/audio/speech"}`))
	badReq.Header.Set("Content-Type", "application/json")
	s.Handler().ServeHTTP(bad, badReq)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("non-loopback TTS endpoint accepted: %d %s", bad.Code, bad.Body.String())
	}
	okRec := httptest.NewRecorder()
	okReq := httptest.NewRequest(http.MethodPatch, "http://127.0.0.1/api/voice/config", strings.NewReader(`{"voice_mode":"haru-4b","smart_turn":false,"whisper_model":"small","tts_engine":"qwen3-tts-1.7b","tts_endpoint":"http://127.0.0.1:8880/v1/audio/speech","tts_voice":"jf_alpha","voicevox_speaker":8}`))
	okReq.Header.Set("Content-Type", "application/json")
	s.Handler().ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK || !strings.Contains(okRec.Body.String(), `"jf_alpha"`) || !strings.Contains(okRec.Body.String(), `"qwen3-tts-1.7b"`) || !strings.Contains(okRec.Body.String(), `"haru-4b"`) {
		t.Fatalf("config update failed: %d %s", okRec.Code, okRec.Body.String())
	}
	// Verify MLX model routing for 1.7B, 0.6B, and Kokoro.
	if m := resolveMLXModel("", ttsEngineQwen317B); m != defaultQwen3TTS17BModel {
		t.Fatalf("resolveMLXModel(1.7b) = %q", m)
	}
	if m := resolveMLXModel("", ttsEngineQwen3); m != defaultQwen3TTSModel {
		t.Fatalf("resolveMLXModel(0.6b) = %q", m)
	}
	if m := resolveMLXModel("", ttsEngineKokoro); m != defaultKokoroTTSModel {
		t.Fatalf("resolveMLXModel(kokoro) = %q", m)
	}
	// Verify AivisSpeech config acceptance & /speakers auto-discovery + synthesis.
	aivisRec := httptest.NewRecorder()
	aivisReq := httptest.NewRequest(http.MethodPatch, "http://127.0.0.1/api/voice/config", strings.NewReader(`{"voice_mode":"cascade","smart_turn":true,"tts_engine":"aivisspeech"}`))
	aivisReq.Header.Set("Content-Type", "application/json")
	s.Handler().ServeHTTP(aivisRec, aivisReq)
	if aivisRec.Code != http.StatusOK || !strings.Contains(aivisRec.Body.String(), `"aivisspeech"`) {
		t.Fatalf("aivisspeech config update failed: %d %s", aivisRec.Code, aivisRec.Body.String())
	}
	// Verify VOICEVOX / AivisSpeech 2-step synthesis + speaker discovery against a mock loopback server.
	vv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/speakers":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"name":"Anneli","styles":[{"name":"ノーマル","id":888753760}]}]`))
		case "/audio_query":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"accent_phrases":[]}`))
		case "/synthesis":
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write([]byte("RIFFmockvoicevox"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer vv.Close()
	if sp := v.resolveAivisSpeaker(context.Background(), vv.URL, 0); sp != 888753760 {
		t.Fatalf("resolveAivisSpeaker = %d, want 888753760", sp)
	}
	wav, mime, err := speakVoicevox(context.Background(), vv.URL, 8, "こんにちは")
	if err != nil || mime != "audio/wav" || string(wav) != "RIFFmockvoicevox" {
		t.Fatalf("speakVoicevox = %q %q %v", wav, mime, err)
	}
	// Verify POST /api/voice/preview returns synthesized audio.
	prevServer := &Server{History: store.Store{Root: t.TempDir(), Enabled: true}, ASR: fakeASR{text: "ok"}, TTS: fakeTTS{}}
	prevRec := httptest.NewRecorder()
	prevReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/voice/preview", strings.NewReader(`{"lang":"ja"}`))
	prevReq.Header.Set("Content-Type", "application/json")
	prevServer.Handler().ServeHTTP(prevRec, prevReq)
	if prevRec.Code != http.StatusOK || prevRec.Header().Get("Content-Type") != "audio/wav" {
		t.Fatalf("voice preview failed: %d %s", prevRec.Code, prevRec.Body.String())
	}
	if cleaned := cleanForSpeech("你好 **世界** `code` [链接](https://example.com) ```go\nx := 1\n```"); cleaned != "你好 世界 code 链接" {
		t.Fatalf("cleanForSpeech = %q", cleaned)
	}
	if transcript := cleanWhisperTranscript("[BLANK_AUDIO] 你好世界 (music)"); transcript != "你好世界" {
		t.Fatalf("cleanWhisperTranscript = %q", transcript)
	}
	if detectSentenceLang("今日はいい天気ですね。", "zh") != "ja" || detectSentenceLang("今天天气真好。", "ja") != "zh" || detectSentenceLang("Hello world!", "ja") != "en" {
		t.Fatal("detectSentenceLang misclassified script")
	}
	var sp sentenceSplitter
	s1 := sp.Push("こんにちは！今日はいい天気")
	s2 := sp.Push("ですね。散歩しましょう。")
	s3 := sp.Flush()
	all := append(append(s1, s2...), s3...)
	if len(all) != 3 || all[0] != "こんにちは！" || all[1] != "今日はいい天気ですね。" || all[2] != "散歩しましょう。" {
		t.Fatalf("sentenceSplitter = %#v", all)
	}
	var eager sentenceSplitter
	first := eager.Push("そうですね、今日は本当にいい天気なので、公園へ行きましょう。")
	if len(first) < 2 || !strings.HasSuffix(first[0], "、") {
		t.Fatalf("eager first-clause split failed: %#v", first)
	}
}

func TestRealtimeVoiceWebSocketStreamsSentences(t *testing.T) {
	history := store.Store{Root: t.TempDir(), Enabled: true}
	var gotThinking chat.Thinking
	backend := backendFunc(func(_ context.Context, req chat.Request, onText func(string)) chat.Result {
		gotThinking = req.Thinking
		onText("こんにちは！")
		onText("今日も頑張りましょう。")
		return chat.Result{Text: "こんにちは！今日も頑張りましょう。"}
	})
	s := &Server{History: history, Backend: backend, Model: "qwen4", ASR: fakeASR{text: "おはよう"}, TTS: fakeTTS{}}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	// Create session
	resp, err := http.Post(srv.URL+"/api/sessions", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	var sess sessionView
	if err := json.NewDecoder(resp.Body).Decode(&sess); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	// Dial raw TCP & perform RFC 6455 client handshake.
	addr := strings.TrimPrefix(srv.URL, "http://")
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	reqStr := "GET /api/sessions/" + sess.ID + "/voice/ws?lang=ja HTTP/1.1\r\n" +
		"Host: " + addr + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n" +
		"Sec-WebSocket-Version: 13\r\n\r\n"
	if _, err := io.WriteString(conn, reqStr); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "101") {
		t.Fatalf("ws upgrade failed: %q %v", statusLine, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}

	// Send a masked binary frame containing fake WAV audio.
	writeMasked := func(op byte, data []byte) {
		var hdr []byte
		hdr = append(hdr, 0x80|op, 0x80|byte(len(data)))
		mask := [4]byte{1, 2, 3, 4}
		hdr = append(hdr, mask[:]...)
		masked := make([]byte, len(data))
		for i, b := range data {
			masked[i] = b ^ mask[i%4]
		}
		_, _ = conn.Write(append(hdr, masked...))
	}
	writeMasked(wsOpBinary, []byte("RIFFfakewav"))

	readFrame := func() map[string]any {
		var hdr [2]byte
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			t.Fatalf("read ws hdr: %v", err)
		}
		n := int(hdr[1] & 0x7F)
		if n == 126 {
			var ext [2]byte
			_, _ = io.ReadFull(br, ext[:])
			n = int(binary.BigEndian.Uint16(ext[:]))
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(br, buf); err != nil {
			t.Fatalf("read ws body: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal(buf, &m); err != nil {
			t.Fatalf("unmarshal ws json %q: %v", buf, err)
		}
		return m
	}

	var audioCount int
	var sawTranscript, sawTurnDone bool
	for !sawTurnDone {
		msg := readFrame()
		switch msg["type"] {
		case "transcript":
			if msg["text"] == "おはよう" {
				sawTranscript = true
			}
		case "audio":
			audioCount++
		case "turn_done":
			sawTurnDone = true
		case "error":
			t.Fatalf("unexpected ws error: %v", msg)
		}
	}
	if !sawTranscript || audioCount != 2 || gotThinking != "off" {
		t.Fatalf("ws streaming result: transcript=%t audioChunks=%d thinking=%q", sawTranscript, audioCount, gotThinking)
	}
	loaded, err := history.Load(sess.ID)
	if err != nil || len(loaded.Turns) != 1 || loaded.Turns[0].User != "おはよう" {
		t.Fatalf("voice ws turn not saved: %+v %v", loaded.Turns, err)
	}
}
