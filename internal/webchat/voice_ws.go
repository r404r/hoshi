package webchat

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/store"
)

// sentenceSplitter extracts speakable sentences from streaming LLM deltas.
// For the first chunk it splits eagerly on the first clause boundary to minimize
// time-to-first-audio; afterwards it splits on natural sentence boundaries.
type sentenceSplitter struct {
	buf       strings.Builder
	firstSent bool
}

func (sp *sentenceSplitter) Push(chunk string) []string {
	if chunk == "" {
		return nil
	}
	sp.buf.WriteString(chunk)
	return sp.extract(false)
}

func (sp *sentenceSplitter) Flush() []string {
	return sp.extract(true)
}

func (sp *sentenceSplitter) extract(flush bool) []string {
	var out []string
	for {
		s := sp.buf.String()
		if s == "" {
			break
		}
		cut := findSentenceCut(s, !sp.firstSent)
		if cut < 0 {
			if flush {
				if cleaned := cleanForSpeech(s); cleaned != "" {
					out = append(out, cleaned)
					sp.firstSent = true
				}
				sp.buf.Reset()
			}
			break
		}
		part := s[:cut]
		rest := s[cut:]
		sp.buf.Reset()
		sp.buf.WriteString(rest)
		if cleaned := cleanForSpeech(part); cleaned != "" {
			out = append(out, cleaned)
			sp.firstSent = true
		}
	}
	return out
}

func findSentenceCut(s string, eagerFirst bool) int {
	// Skip splitting inside unclosed fenced code blocks.
	if strings.Count(s, "```")%2 == 1 {
		return -1
	}
	runeCount := 0
	lastClause := -1
	for i, r := range s {
		runeCount++
		nextIdx := i + utf8.RuneLen(r)
		switch r {
		case '。', '！', '？', '\n':
			if runeCount >= 3 {
				return nextIdx
			}
		case '.', '!', '?':
			// Require whitespace or end-of-chunk after ASCII punctuation so decimals/URLs don't split.
			if runeCount >= 6 && (nextIdx == len(s) || s[nextIdx] == ' ' || s[nextIdx] == '\n' || s[nextIdx] == '\t') {
				return nextIdx
			}
		case '、', '，', ',', '；', ';':
			if eagerFirst && runeCount >= 10 {
				return nextIdx
			}
			if runeCount >= 18 {
				lastClause = nextIdx
			}
		}
		if runeCount >= 48 && lastClause > 0 {
			return lastClause
		}
	}
	return -1
}

func voiceSystemPrompt(base, lang string) string {
	var instruction string
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "ja", "ja-jp":
		instruction = "現在は音声会話モードです。自然で親しみやすい話し言葉の日本語で、簡潔に答えてください。箇条書きやMarkdown記号、コードブロックは使わず、1〜3文程度でテンポよく会話してください。"
	case "zh", "zh-cn":
		instruction = "当前是实时语音对话模式。请用自然简洁的口语回答，不要输出 Markdown 符号、长列表或代码块，每次回答控制在 1 到 3 句左右，方便语音朗读与连续对话。"
	case "en", "en-us":
		instruction = "You are in real-time voice conversation mode. Reply in natural, concise spoken English (1 to 3 sentences). Avoid Markdown formatting, bullet lists, or code blocks."
	default:
		instruction = "You are in real-time voice conversation mode. Reply concisely in natural spoken language matching the user's language (1 to 3 sentences). Avoid Markdown symbols, bullet lists, or code blocks."
	}
	if strings.TrimSpace(base) == "" {
		return instruction
	}
	return base + "\n\n" + instruction
}

type wsClientControl struct {
	Type string `json:"type"`
	Lang string `json:"lang"`
}

func (s *Server) voiceWS(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if strings.HasPrefix(sessionID, "pi-") {
		writeError(w, http.StatusForbidden, "Pi sessions are read-only")
		return
	}
	if !s.voiceModeAvailable() {
		writeError(w, http.StatusNotImplemented, "Offline local voice engine is not ready")
		return
	}
	conn, err := upgradeWebSocket(w, r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	defer conn.Close()

	status := s.voiceStatusSnapshot()
	voiceLang := r.URL.Query().Get("lang")
	if voiceLang == "" {
		voiceLang = s.Language
	}
	if voiceLang == "" {
		voiceLang = "auto"
	}

	var mu sync.Mutex
	var activeCancel context.CancelFunc
	var turnSeq int
	var segMu sync.Mutex
	var segParts []string
	var segWG sync.WaitGroup
	var previewBusy bool

	cancelActive := func() {
		mu.Lock()
		cancel := activeCancel
		activeCancel = nil
		mu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
	resetSegments := func() {
		segMu.Lock()
		segParts = nil
		segMu.Unlock()
	}
	defer cancelActive()

	_ = conn.WriteJSON(map[string]any{
		"type":   "state",
		"state":  "listening",
		"engine": status.EngineSummary(),
	})

	for {
		op, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		switch op {
		case wsOpText:
			var ctrl wsClientControl
			if json.Unmarshal(data, &ctrl) != nil {
				continue
			}
			switch ctrl.Type {
			case "config":
				if ctrl.Lang != "" {
					mu.Lock()
					voiceLang = ctrl.Lang
					mu.Unlock()
				}
			case "interrupt":
				cancelActive()
				resetSegments()
				_ = conn.WriteJSON(map[string]any{"type": "interrupted"})
			}
		case wsOpBinary:
			if len(data) == 0 {
				continue
			}
			// Binary frame framing:
			//   0x01 + WAV : incremental finalized speech segment (transcribed while user keeps speaking)
			//   0x02 + WAV : non-accumulating live interim caption preview
			//   0x03 + WAV : Smart Turn v3 prosody check (returns turn_check {complete, probability})
			//   0x00 + WAV or raw RIFF...WAV : final utterance tail -> triggers LLM + streaming TTS
			mode := byte(0x00)
			payload := data
			if !isWAVData(data) && len(data) > 1 && (data[0] == 0x00 || data[0] == 0x01 || data[0] == 0x02 || data[0] == 0x03) {
				mode = data[0]
				payload = data[1:]
			}
			if len(payload) == 0 {
				continue
			}
			audioCopy := append([]byte(nil), payload...)
			mu.Lock()
			lang := voiceLang
			mu.Unlock()

			switch mode {
			case 0x03:
				go func() {
					complete, prob := true, 1.0
					if lv, ok := s.ASR.(*LocalVoice); ok {
						cfg := lv.Config()
						if cfg.SmartTurn != nil && *cfg.SmartTurn && lv.hasSmartTurn() {
							stCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
							c, p, err := lv.PredictTurnComplete(stCtx, audioCopy)
							cancel()
							if err == nil {
								complete, prob = c, p
							}
						}
					}
					_ = conn.WriteJSON(map[string]any{
						"type":        "turn_check",
						"complete":    complete,
						"probability": prob,
					})
				}()
			case 0x01:
				// Transcribe completed speech segment in background while user keeps talking.
				segWG.Add(1)
				go func() {
					defer segWG.Done()
					segCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					part, err := s.transcribeAudio(segCtx, audioCopy, "audio/wav", lang)
					part = strings.TrimSpace(part)
					if err != nil || part == "" {
						return
					}
					segMu.Lock()
					segParts = append(segParts, part)
					joined := strings.Join(segParts, " ")
					segMu.Unlock()
					_ = conn.WriteJSON(map[string]any{"type": "transcript_partial", "text": joined})
				}()
			case 0x02:
				// Live preview while user is still speaking a continuous clause; skip if busy.
				segMu.Lock()
				if previewBusy {
					segMu.Unlock()
					continue
				}
				previewBusy = true
				prefix := strings.Join(segParts, " ")
				segMu.Unlock()
				go func() {
					defer func() {
						segMu.Lock()
						previewBusy = false
						segMu.Unlock()
					}()
					pCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					part, err := s.transcribeAudio(pCtx, audioCopy, "audio/wav", lang)
					part = strings.TrimSpace(part)
					if err != nil || part == "" {
						return
					}
					combined := part
					if prefix != "" {
						combined = prefix + " " + part
					}
					_ = conn.WriteJSON(map[string]any{"type": "transcript_partial", "text": combined})
				}()
			default:
				cancelActive()
				mu.Lock()
				turnSeq++
				mySeq := turnSeq
				turnCtx, cancel := context.WithCancel(context.Background())
				activeCancel = cancel
				mu.Unlock()
				go func() {
					defer func() {
						cancel()
						mu.Lock()
						if turnSeq == mySeq {
							activeCancel = nil
						}
						mu.Unlock()
					}()
					segWG.Wait()
					segMu.Lock()
					prefix := strings.Join(segParts, " ")
					segParts = nil
					segMu.Unlock()
					s.runRealtimeVoiceTurn(turnCtx, conn, sessionID, prefix, audioCopy, lang)
				}()
			}
		}
	}
}

func (s *Server) runRealtimeVoiceTurn(ctx context.Context, conn *wsConn, sessionID, prefixTranscript string, audio []byte, lang string) {
	_ = conn.WriteJSON(map[string]any{"type": "state", "state": "transcribing"})
	tail, err := s.transcribeAudio(ctx, audio, "audio/wav", lang)
	if ctx.Err() != nil {
		return
	}
	if err != nil && strings.TrimSpace(prefixTranscript) == "" {
		_ = conn.WriteJSON(map[string]any{"type": "error", "error": err.Error()})
		_ = conn.WriteJSON(map[string]any{"type": "state", "state": "listening"})
		return
	}
	tail = strings.TrimSpace(tail)
	transcript := tail
	if prefixTranscript != "" {
		if tail != "" {
			transcript = strings.TrimSpace(prefixTranscript) + " " + tail
		} else {
			transcript = strings.TrimSpace(prefixTranscript)
		}
	}
	if transcript == "" {
		_ = conn.WriteJSON(map[string]any{"type": "state", "state": "listening"})
		return
	}
	_ = conn.WriteJSON(map[string]any{"type": "transcript", "text": transcript})

	// Lock session for the LLM + persistence turn.
	session, unlock, lockErr := s.lockConversationSilent(sessionID)
	if lockErr != nil {
		_ = conn.WriteJSON(map[string]any{"type": "error", "error": lockErr.Error()})
		_ = conn.WriteJSON(map[string]any{"type": "state", "state": "listening"})
		return
	}
	defer unlock()
	if session.Model == "" {
		session.Model = s.Model
	}
	if session.Pi != nil && !store.IsHoshiPiSession(session.Pi) {
		_ = conn.WriteJSON(map[string]any{"type": "error", "error": "Pi sessions are read-only"})
		return
	}

	replyLang := lang
	if replyLang == "" || strings.EqualFold(replyLang, "auto") {
		replyLang = detectSentenceLang(transcript, "zh")
	}

	_ = conn.WriteJSON(map[string]any{"type": "state", "state": "thinking"})
	backend, request, piConversation := s.conversationRequest(session, transcript, nil)
	request.Thinking = chat.ThinkingOff
	request.System = voiceSystemPrompt(request.System, replyLang)
	if piConversation != nil {
		if _, err := piConversation.CompactIfNeeded(ctx, request); err != nil {
			if ctx.Err() == nil {
				_ = conn.WriteJSON(map[string]any{"type": "error", "error": "Could not prepare session context"})
			}
			return
		}
	}

	// Ordered asynchronous TTS synthesis pipeline so sentences play strictly in
	// order while synthesizing concurrently with LLM generation.
	type ttsJob struct {
		seq  int
		text string
		done chan struct{}
		data []byte
		mime string
		err  error
	}
	jobs := make(chan *ttsJob, 32)
	sem := make(chan struct{}, 2)
	var ttsWG sync.WaitGroup
	var senderWG sync.WaitGroup
	senderWG.Add(1)
	go func() {
		defer senderWG.Done()
		firstAudio := true
		for job := range jobs {
			select {
			case <-ctx.Done():
				return
			case <-job.done:
			}
			if ctx.Err() != nil {
				return
			}
			if job.err != nil || len(job.data) == 0 {
				continue
			}
			if firstAudio {
				firstAudio = false
				_ = conn.WriteJSON(map[string]any{"type": "state", "state": "speaking"})
			}
			_ = conn.WriteJSON(map[string]any{
				"type": "audio",
				"seq":  job.seq,
				"mime": job.mime,
				"text": job.text,
				"data": base64.StdEncoding.EncodeToString(job.data),
			})
		}
	}()

	nextSeq := 0
	enqueueSentence := func(sentence string) {
		if ctx.Err() != nil || strings.TrimSpace(sentence) == "" {
			return
		}
		job := &ttsJob{seq: nextSeq, text: sentence, done: make(chan struct{})}
		nextSeq++
		select {
		case jobs <- job:
		case <-ctx.Done():
			return
		}
		ttsWG.Add(1)
		go func() {
			defer ttsWG.Done()
			defer close(job.done)
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				job.err = ctx.Err()
				return
			}
			data, mime, ttsErr := s.speakText(ctx, sentence, replyLang)
			job.data, job.mime, job.err = data, mime, ttsErr
		}()
	}

	var splitter sentenceSplitter
	var answer strings.Builder
	persistRetry := request.OnRetry
	request.OnRetry = func(attempt, limit int, delay time.Duration) error {
		answer.Reset()
		splitter.buf.Reset()
		if persistRetry != nil {
			return persistRetry(attempt, limit, delay)
		}
		return nil
	}
	request.OnContextRetry = func() error {
		answer.Reset()
		splitter.buf.Reset()
		return nil
	}

	result := backend.Send(ctx, request, func(chunk string) {
		if ctx.Err() != nil {
			return
		}
		answer.WriteString(chunk)
		_ = conn.WriteJSON(map[string]any{
			"type": "assistant_delta",
			"text": chunk,
			"full": answer.String(),
		})
		for _, sentence := range splitter.Push(chunk) {
			enqueueSentence(sentence)
		}
	})

	if ctx.Err() == nil {
		for _, sentence := range splitter.Flush() {
			enqueueSentence(sentence)
		}
	}
	close(jobs)
	ttsWG.Wait()
	senderWG.Wait()

	if result.Text == "" {
		result.Text = answer.String()
	}
	if result.Err != nil && ctx.Err() == nil {
		_ = conn.WriteJSON(map[string]any{"type": "error", "error": result.Err.Error()})
		_ = conn.WriteJSON(map[string]any{"type": "state", "state": "listening"})
		return
	}

	status := "complete"
	if ctx.Err() != nil || result.StopReason == "interrupted" {
		status = "interrupted"
	}
	saved := false
	if strings.TrimSpace(result.Text) != "" {
		if session.Name == "New chat" {
			session.Name = firstRunes(transcript, 48)
		}
		_ = s.History.State(&session)
		if session.Pi == nil {
			turn := store.Turn{Model: session.Model, User: transcript, Assistant: result.Text, Usage: result.Usage, Status: status}
			if err := s.History.SaveTurn(&session, turn, nil); err == nil {
				saved = true
			}
		} else {
			saved = true
		}
		s.invalidateSessionIndex()
	}

	if ctx.Err() == nil {
		_ = conn.WriteJSON(map[string]any{"type": "turn_done", "turn_saved": saved})
	}
}

// voiceHaruWS proxies a 133ms 24kHz full-duplex WebSocket session between the
// browser and Hoshi's managed local haru_mlx bridge server.
func (s *Server) voiceHaruWS(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if strings.HasPrefix(sessionID, "pi-") {
		writeError(w, http.StatusForbidden, "Pi sessions are read-only")
		return
	}
	lv, ok := s.ASR.(*LocalVoice)
	if !ok || !lv.hasHaru() {
		writeError(w, http.StatusNotImplemented, "Haru-4B (MLX) is not installed")
		return
	}
	clientConn, err := upgradeWebSocket(w, r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	defer clientConn.Close()

	lang := r.URL.Query().Get("lang")
	if lang == "" {
		lang = "ja"
	}
	_ = clientConn.WriteJSON(map[string]any{"type": "state", "state": "loading", "detail": "Starting Haru-4B MLX server…"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	addr, err := lv.ensureHaruServer(ctx)
	if err != nil {
		_ = clientConn.WriteJSON(map[string]any{"type": "error", "error": err.Error()})
		return
	}
	refPath := lv.ensureHaruReferenceAudio(ctx, lang)
	wsPath := "/duplex?lang=" + url.QueryEscape(lang)
	if refPath != "" {
		wsPath += "&ref=" + url.QueryEscape(refPath)
	}
	upstream, err := dialLocalWS(ctx, addr, wsPath)
	if err != nil {
		_ = clientConn.WriteJSON(map[string]any{"type": "error", "error": err.Error()})
		return
	}
	defer upstream.Close()

	done := make(chan struct{}, 2)
	// Browser -> Haru
	go func() {
		defer func() { done <- struct{}{} }()
		for {
			op, data, err := clientConn.ReadMessage()
			if err != nil {
				return
			}
			if err := upstream.writeClientFrame(op, data); err != nil {
				return
			}
		}
	}()
	// Haru -> Browser
	go func() {
		defer func() { done <- struct{}{} }()
		for {
			op, data, err := upstream.ReadMessage()
			if err != nil {
				return
			}
			if op == wsOpBinary {
				if err := clientConn.WriteBinary(data); err != nil {
					return
				}
			} else if op == wsOpText {
				if err := clientConn.WriteText(data); err != nil {
					return
				}
			}
		}
	}()
	<-done
}
