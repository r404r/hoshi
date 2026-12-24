package webchat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/pimsg"
	pisession "github.com/iamcheyan/hoshi/internal/session"
	"github.com/iamcheyan/hoshi/internal/store"
)

type backendFunc func(context.Context, chat.Request, func(string)) chat.Result

func (f backendFunc) Send(ctx context.Context, req chat.Request, onText func(string)) chat.Result {
	return f(ctx, req, onText)
}

func TestWebChatStoresNoToolsAndSendsUploadedTextAndImage(t *testing.T) {
	history := store.Store{Root: t.TempDir(), Enabled: true, SaveImages: true}
	var received chat.Request
	backend := backendFunc(func(_ context.Context, req chat.Request, onText func(string)) chat.Result {
		received = req
		onText("Reply from test backend")
		return chat.Result{Text: "Reply from test backend", StopReason: "end_turn"}
	})
	handler := (&Server{History: history, Backend: backend, Model: "test-model"}).Handler()
	create := httptest.NewRecorder()
	createRequest := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/sessions", nil)
	handler.ServeHTTP(create, createRequest)
	if create.Code != http.StatusOK {
		t.Fatalf("create status %d: %s", create.Code, create.Body.String())
	}
	var session sessionView
	if err := json.Unmarshal(create.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	imageData := new(bytes.Buffer)
	pic := image.NewRGBA(image.Rect(0, 0, 2, 2))
	pic.Set(0, 0, color.White)
	if err := png.Encode(imageData, pic); err != nil {
		t.Fatal(err)
	}
	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	_ = writer.WriteField("message", "Review these attachments")
	file, err := writer.CreateFormFile("files", "Makefile")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = file.Write([]byte("plain uploaded text"))
	imageFile, err := writer.CreateFormFile("files", "pixel.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = imageFile.Write(imageData.Bytes())
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/sessions/"+session.ID+"/messages", body)
	request.Host = "127.0.0.1"
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("send status %d: %s", response.Code, response.Body.String())
	}
	if len(received.Tools) != 0 || received.ToolHandler != nil || received.ToolRichHandler != nil {
		t.Fatalf("web request enabled tools: %+v", received)
	}
	if len(received.Images) != 1 || !strings.Contains(received.Text, "plain uploaded text") || !strings.Contains(received.Text, "Review these attachments") {
		t.Fatalf("uploaded inputs missing: text=%q images=%d", received.Text, len(received.Images))
	}
	loaded, err := history.Load(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Turns) != 1 || loaded.Turns[0].Assistant != "Reply from test backend" || len(loaded.Turns[0].Attachments) != 1 {
		t.Fatalf("conversation was not persisted: %+v", loaded)
	}
	if loaded.Name != "Review these attachments" {
		t.Fatalf("conversation title = %q", loaded.Name)
	}
	getRec := httptest.NewRecorder()
	getReq := httptest.NewRequest(http.MethodGet, "/api/sessions/"+session.ID, nil)
	getReq.Host = "127.0.0.1"
	handler.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("get session status %d", getRec.Code)
	}
	var got sessionView
	if err := json.Unmarshal(getRec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Turns) != 1 || len(got.Turns[0].Attachments) != 1 {
		t.Fatalf("expected 1 attachment view: %+v", got.Turns)
	}
	att := got.Turns[0].Attachments[0]
	if att.Name != "pixel.png" || att.URL == "" {
		t.Fatalf("expected lowercase name and thumbnail URL, got %+v", att)
	}
	imgRec := httptest.NewRecorder()
	imgReq := httptest.NewRequest(http.MethodGet, att.URL, nil)
	imgReq.Host = "127.0.0.1"
	handler.ServeHTTP(imgRec, imgReq)
	if imgRec.Code != http.StatusOK || imgRec.Header().Get("Content-Type") != "image/png" || imgRec.Body.Len() == 0 {
		t.Fatalf("attachment endpoint failed: code=%d type=%q len=%d", imgRec.Code, imgRec.Header().Get("Content-Type"), imgRec.Body.Len())
	}
}

func TestWebChatRejectsRenamedUnsupportedImage(t *testing.T) {
	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	imageFile, err := writer.CreateFormFile("files", "image.png")
	if err != nil {
		t.Fatal(err)
	}
	if err := gif.Encode(imageFile, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "http://localhost/api/sessions/local/messages", body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response := httptest.NewRecorder()
	(&Server{}).sendMessage(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "PNG/JPEG") {
		t.Fatalf("unsupported format response: %d %s", response.Code, response.Body.String())
	}
}

func TestWebChatUsesInstalledLocalModelAndLanguageSetting(t *testing.T) {
	history := store.Store{Root: t.TempDir(), Enabled: true}
	var routedToLocal bool
	remote := backendFunc(func(_ context.Context, _ chat.Request, _ func(string)) chat.Result {
		return chat.Result{Text: "remote", StopReason: "end_turn"}
	})
	local := backendFunc(func(_ context.Context, req chat.Request, onText func(string)) chat.Result {
		routedToLocal = req.Model == "llama3:latest" && len(req.Tools) == 0
		onText("local reply")
		return chat.Result{Text: "local reply", StopReason: "end_turn"}
	})
	server := &Server{History: history, Backend: remote, LocalModelBackend: local, Model: "remote-model", Language: "ja", ListLocalModels: func(context.Context) ([]string, error) { return []string{"llama3:latest"}, nil }}
	handler := server.Handler()
	settings := httptest.NewRecorder()
	handler.ServeHTTP(settings, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/settings", nil))
	if !strings.Contains(settings.Body.String(), `"language":"ja"`) {
		t.Fatalf("unexpected settings: %s", settings.Body.String())
	}
	models := httptest.NewRecorder()
	handler.ServeHTTP(models, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/models", nil))
	if !strings.Contains(models.Body.String(), "llama3:latest") {
		t.Fatalf("installed model missing: %s", models.Body.String())
	}
	created := httptest.NewRecorder()
	handler.ServeHTTP(created, httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/sessions", nil))
	var session sessionView
	if err := json.Unmarshal(created.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	selectBody := strings.NewReader(`{"model":"llama3:latest"}`)
	selected := httptest.NewRecorder()
	selectRequest := httptest.NewRequest(http.MethodPost, "/api/sessions/"+session.ID+"/model", selectBody)
	selectRequest.Host = "127.0.0.1"
	selectRequest.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(selected, selectRequest)
	if selected.Code != http.StatusOK {
		t.Fatalf("model selection failed: %d %s", selected.Code, selected.Body.String())
	}
	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	_ = writer.WriteField("message", "hi")
	_ = writer.Close()
	request := httptest.NewRequest(http.MethodPost, "/api/sessions/"+session.ID+"/messages", body)
	request.Host = "127.0.0.1"
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !routedToLocal {
		t.Fatalf("model did not route to installed local backend: code=%d local=%t", response.Code, routedToLocal)
	}
	// Switching back to the default configured model should succeed and route to remote backend.
	switchBack := httptest.NewRecorder()
	backReq := httptest.NewRequest(http.MethodPost, "/api/sessions/"+session.ID+"/model", strings.NewReader(`{"model":"remote-model"}`))
	backReq.Host = "127.0.0.1"
	backReq.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(switchBack, backReq)
	if switchBack.Code != http.StatusOK {
		t.Fatalf("switch back to default model failed: %d %s", switchBack.Code, switchBack.Body.String())
	}
}

func TestWebChatStopGenerationPersistsPartialTurn(t *testing.T) {
	history := store.Store{Root: t.TempDir(), Enabled: true}
	started := make(chan struct{})
	backend := backendFunc(func(ctx context.Context, _ chat.Request, onText func(string)) chat.Result {
		onText("partial answer")
		close(started)
		<-ctx.Done()
		return chat.Result{Text: "partial answer", StopReason: "interrupted", Err: ctx.Err()}
	})
	server := &Server{History: history, Backend: backend, Model: "test-model"}
	handler := server.Handler()
	create := httptest.NewRecorder()
	handler.ServeHTTP(create, httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/sessions", nil))
	var session sessionView
	if err := json.Unmarshal(create.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	_ = writer.WriteField("message", "keep writing")
	_ = writer.Close()
	request := httptest.NewRequest(http.MethodPost, "/api/sessions/"+session.ID+"/messages", body)
	request.Host = "127.0.0.1"
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { handler.ServeHTTP(response, request); close(done) }()
	<-started
	stop := httptest.NewRecorder()
	handler.ServeHTTP(stop, httptest.NewRequest(http.MethodDelete, "http://127.0.0.1/api/sessions/"+session.ID+"/generation", nil))
	<-done
	if !strings.Contains(response.Body.String(), "event: stopped") {
		t.Fatalf("stop event missing: %s", response.Body.String())
	}
	loaded, err := history.Load(session.ID)
	if err != nil || len(loaded.Turns) != 1 || loaded.Turns[0].Status != "interrupted" || loaded.Turns[0].Assistant != "partial answer" {
		t.Fatalf("partial turn not persisted: turns=%+v err=%v", loaded.Turns, err)
	}
}

func TestWebChatStopBeforeTokenPreservesPromptForFollowUp(t *testing.T) {
	history := store.Store{Root: t.TempDir(), Enabled: true}
	started := make(chan struct{})
	var calls atomic.Int32
	var followupHistory []chat.Pair
	backend := backendFunc(func(ctx context.Context, req chat.Request, _ func(string)) chat.Result {
		if calls.Add(1) == 1 {
			close(started)
			<-ctx.Done()
			return chat.Result{StopReason: "interrupted", Err: ctx.Err()}
		}
		followupHistory = append([]chat.Pair(nil), req.History...)
		return chat.Result{Text: "continued", StopReason: "end_turn"}
	})
	server := &Server{History: history, Backend: backend, Model: "test-model"}
	handler := server.Handler()
	created := httptest.NewRecorder()
	handler.ServeHTTP(created, httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/sessions", nil))
	var session sessionView
	if err := json.Unmarshal(created.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	send := func(text string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		if err := form.WriteField("message", text); err != nil {
			t.Fatal(err)
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/sessions/"+session.ID+"/messages", &body)
		req.Host = "127.0.0.1"
		req.Header.Set("Content-Type", form.FormDataContentType())
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}
	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() { firstDone <- send("first prompt") }()
	<-started
	stop := httptest.NewRecorder()
	handler.ServeHTTP(stop, httptest.NewRequest(http.MethodDelete, "http://127.0.0.1/api/sessions/"+session.ID+"/generation", nil))
	first := <-firstDone
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), "event: stopped") {
		t.Fatalf("first request was not saved as stopped: %d %s", first.Code, first.Body.String())
	}
	second := send("continue from there")
	if second.Code != http.StatusOK || len(followupHistory) != 1 || followupHistory[0].User != "first prompt" || followupHistory[0].Assistant != chat.InterruptedAssistantContext {
		t.Fatalf("follow-up lost interrupted prompt context: code=%d history=%+v", second.Code, followupHistory)
	}
	loaded, err := history.Load(session.ID)
	if err != nil || len(loaded.Turns) != 2 || loaded.Turns[0].Status != "interrupted" {
		t.Fatalf("interrupted prompt was not persisted: turns=%+v err=%v", loaded.Turns, err)
	}
}

func TestWebSessionManagementRenamePinFolderExportAndDelete(t *testing.T) {
	history := store.Store{Root: t.TempDir(), Enabled: true}
	server := &Server{History: history, Model: "test-model"}
	handler := server.Handler()
	created := httptest.NewRecorder()
	handler.ServeHTTP(created, httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/sessions", nil))
	var session sessionView
	if err := json.Unmarshal(created.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	folder := httptest.NewRecorder()
	folderReq := httptest.NewRequest(http.MethodPost, "/api/folders", strings.NewReader(`{"name":"Research"}`))
	folderReq.Host = "127.0.0.1"
	folderReq.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(folder, folderReq)
	if folder.Code != http.StatusOK {
		t.Fatalf("create folder: %d %s", folder.Code, folder.Body.String())
	}
	update := httptest.NewRecorder()
	updateReq := httptest.NewRequest(http.MethodPatch, "/api/sessions/"+session.ID, strings.NewReader(`{"name":"Pinned chat","pinned":true,"folder":"Research"}`))
	updateReq.Host = "127.0.0.1"
	updateReq.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(update, updateReq)
	if update.Code != http.StatusOK || !strings.Contains(update.Body.String(), `"pinned":true`) || !strings.Contains(update.Body.String(), `"folder":"Research"`) {
		t.Fatalf("update session: %d %s", update.Code, update.Body.String())
	}
	export := httptest.NewRecorder()
	handler.ServeHTTP(export, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/sessions/"+session.ID+"/export", nil))
	if export.Code != http.StatusOK || !strings.Contains(export.Header().Get("Content-Disposition"), "attachment") || !strings.Contains(export.Body.String(), "Pinned chat") {
		t.Fatalf("export: %d %s", export.Code, export.Body.String())
	}
	deleted := httptest.NewRecorder()
	delReq := httptest.NewRequest(http.MethodDelete, "/api/sessions/"+session.ID, nil)
	delReq.Host = "127.0.0.1"
	handler.ServeHTTP(deleted, delReq)
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", deleted.Code)
	}
	if _, err := history.Load(session.ID); err == nil {
		t.Fatal("session still exists")
	}
}

func TestPiSessionsReadOnlyAndDisabled(t *testing.T) {
	server := &Server{History: store.Store{Root: t.TempDir(), Enabled: true}, LoadPiSession: func(string) (store.Session, error) { return store.Session{ID: "pi-test", Name: "pi"}, nil }}
	h := server.Handler()
	for _, tc := range []struct {
		method, path string
		want         int
	}{{"GET", "/api/sessions/pi-test", 404}, {"POST", "/api/sessions/pi-test/messages", 403}, {"POST", "/api/sessions/pi-test/voice", 403}, {"POST", "/api/sessions/pi-test/fork", 404}, {"PATCH", "/api/sessions/pi-test", 403}, {"DELETE", "/api/sessions/pi-test", 403}} {
		r := httptest.NewRequest(tc.method, "http://127.0.0.1"+tc.path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s %s: got %d want %d", tc.method, tc.path, w.Code, tc.want)
		}
	}
}

func TestPiForkCreatesHoshiCopyWithoutChangingSource(t *testing.T) {
	piDir := t.TempDir()
	manager, err := pisession.Create(t.TempDir(), piDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.AppendMessage(pimsg.UserMessage("source prompt", nil, 1)); err != nil {
		t.Fatal(err)
	}
	sourceBytes, err := os.ReadFile(manager.Path())
	if err != nil {
		t.Fatal(err)
	}
	sourceID := manager.Header().ID
	history := store.Store{Root: t.TempDir(), PiDir: piDir, Enabled: true}
	server := &Server{
		History:           history,
		PiSessionsEnabled: true,
		LoadPiSession: func(id string) (store.Session, error) {
			if id != sourceID {
				return store.Session{}, os.ErrNotExist
			}
			session := store.PiSessionView(manager)
			session.ExternalPi = true
			return session, nil
		},
	}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "http://localhost/api/sessions/pi-"+sourceID+"/fork", nil)
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("fork returned %d: %s", recorder.Code, recorder.Body.String())
	}
	var fork sessionView
	if err := json.Unmarshal(recorder.Body.Bytes(), &fork); err != nil {
		t.Fatal(err)
	}
	if fork.ID == "" || fork.ID == sourceID || !strings.Contains(fork.Name, "fork from Pi") {
		t.Fatalf("unexpected Hoshi fork: %+v", fork)
	}
	afterBytes, err := os.ReadFile(manager.Path())
	if err != nil {
		t.Fatal(err)
	}
	if string(afterBytes) != string(sourceBytes) {
		t.Fatal("fork modified the original Pi session")
	}
}

func TestPiTranscriptReadsLatestContentsWithoutIndexRefresh(t *testing.T) {
	path := filepath.Join(t.TempDir(), "external.jsonl")
	var scans atomic.Int32
	server := &Server{
		PiSessionsEnabled: true,
		ListPiSessions: func() []store.Session {
			scans.Add(1)
			return []store.Session{{ID: "pi-external"}}
		},
		LoadPiSession: func(id string) (store.Session, error) {
			text, err := os.ReadFile(path)
			return store.Session{ID: "pi-" + id, Turns: []store.Turn{{Assistant: string(text)}}}, err
		},
	}
	handler := server.Handler()
	for _, text := range []string{"first reply", "second reply"} {
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost/api/sessions/pi-external", nil))
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("live read HTTP %d with Cache-Control %q", w.Code, w.Header().Get("Cache-Control"))
		}
		var view sessionView
		if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		if view.Source != "pi" || len(view.Turns) != 1 || view.Turns[0].Assistant != text {
			t.Fatalf("incorrect live Pi view: %+v", view)
		}
	}
	if scans.Load() > 1 {
		t.Fatal("transcript read triggered an index scan")
	}
}

func TestWebChatServesConfiguredPage(t *testing.T) {
	pagePath := filepath.Join(t.TempDir(), "page.html")
	if err := os.WriteFile(pagePath, []byte("test page"), 0600); err != nil {
		t.Fatal(err)
	}
	handler := (&Server{PagePath: pagePath}).Handler()
	request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Body.String() != "test page" || response.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("configured page response: status=%d type=%q body=%q", response.Code, response.Header().Get("Content-Type"), response.Body.String())
	}
}

func TestWebChatReportsUnavailablePage(t *testing.T) {
	handler := (&Server{PagePath: filepath.Join(t.TempDir(), "missing.html")}).Handler()
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/", nil))
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "Web chat page is unavailable") {
		t.Fatalf("missing page response: status=%d body=%q", response.Code, response.Body.String())
	}
}

// The chat page is bundled, so a default build serves it without any plugin.
func TestWebChatServesEmbeddedPageByDefault(t *testing.T) {
	handler := (&Server{}).Handler()
	for _, path := range []string{"/", "/c/demo-session-123"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+path, nil))
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "<html") {
			t.Fatalf("embedded page response for %s: status=%d body=%q", path, response.Code, response.Body.String()[:min(80, response.Body.Len())])
		}
	}
	for _, iconPath := range []string{"/favicon.svg", "/favicon.ico"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+iconPath, nil))
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "image/svg+xml" || !strings.Contains(response.Body.String(), "<svg") {
			t.Fatalf("favicon response for %s: status=%d type=%q", iconPath, response.Code, response.Header().Get("Content-Type"))
		}
	}
}

func TestWebChatRejectsNonLocalHost(t *testing.T) {
	handler := (&Server{}).Handler()
	request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/", nil)
	request.Host = "example.com"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("status %d, expected forbidden", response.Code)
	}
}

func TestWebChatStreamsGeneratedTextAndRendersMarkdown(t *testing.T) {
	history := store.Store{Root: t.TempDir(), Enabled: true}
	backend := backendFunc(func(_ context.Context, _ chat.Request, onText func(string)) chat.Result {
		onText("**first**")
		onText("\n\n- second")
		return chat.Result{Text: "**first**\n\n- second", StopReason: "end_turn", Usage: &chat.Usage{InputTokens: 3, OutputTokens: 4}}
	})
	handler := (&Server{History: history, Backend: backend, Model: "test-model"}).Handler()
	create := httptest.NewRecorder()
	handler.ServeHTTP(create, httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/sessions", nil))
	var session sessionView
	if err := json.Unmarshal(create.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	_ = writer.WriteField("message", "stream this")
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/sessions/"+session.ID+"/messages", body)
	request.Host = "127.0.0.1"
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "event: delta") || !strings.Contains(response.Body.String(), "event: done") || !strings.Contains(response.Body.String(), `"html":"\u003cp\u003e\u003cstrong\u003efirst\u003c/strong`) {
		t.Fatalf("unexpected stream %d %q", response.Code, response.Body.String())
	}
	loaded, err := history.Load(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Turns) != 1 || !strings.Contains(renderMarkdown(loaded.Turns[0].Assistant), "<strong>first</strong>") {
		t.Fatalf("markdown was not retained/renderable: %+v", loaded.Turns)
	}
}

func TestPiWebContextOverflowRecovery(t *testing.T) {
	for _, overflowAgain := range []bool{false, true} {
		t.Run(fmt.Sprintf("second-overflow-%t", overflowAgain), func(t *testing.T) {
			const old = "old context marker"
			var calls atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				payload := string(body)
				if n := calls.Add(1); n == 1 || n == 3 && overflowAgain {
					if n == 1 && !strings.Contains(payload, old) {
						t.Error("initial request lost old context")
					}
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprint(w, "{\"error\":{\"code\":\"context_length_exceeded\"}}")
					return
				} else if n == 2 {
					if !strings.Contains(payload, "context summarization assistant") || !strings.Contains(payload, old) {
						t.Error("missing summary request or old context")
					}
					fmt.Fprint(w, "{\"choices\":[{\"message\":{\"content\":\"checkpoint marker\"},\"finish_reason\":\"stop\"}]}")
					return
				} else if n != 3 || strings.Contains(payload, old) || !strings.Contains(payload, "checkpoint marker") || strings.Count(payload, "new prompt") != 1 {
					t.Error("retry did not use the compacted projection and exactly one user prompt")
				}
				fmt.Fprint(w, "{\"choices\":[{\"message\":{\"content\":\"recovered\"},\"finish_reason\":\"stop\"}]}")
			}))
			defer provider.Close()
			history := store.Store{Root: t.TempDir(), PiDir: t.TempDir(), Enabled: true}
			session := history.New("Test", "fixture")
			for _, message := range []pimsg.Message{
				chat.PiUserMessage(chat.Prompt{Text: old}),
				{Role: pimsg.RoleAssistant, Content: chat.PiUserMessage(chat.Prompt{Text: "old answer"}).Content, StopReason: pimsg.StopStop},
				chat.PiUserMessage(chat.Prompt{Text: strings.Repeat("x", 80000)}),
				{Role: pimsg.RoleAssistant, Content: chat.PiUserMessage(chat.Prompt{Text: "recent answer"}).Content, StopReason: pimsg.StopStop},
			} {
				if _, err := session.Pi.AppendMessage(message); err != nil {
					t.Fatal(err)
				}
			}
			backend := chat.NewOpenAI(provider.URL+"/v1/chat/completions", false)
			handler := (&Server{History: history, Backend: backend, Provider: "openai", API: "openai-completions", Model: "fixture"}).Handler()
			var body bytes.Buffer
			form := multipart.NewWriter(&body)
			if err := form.WriteField("message", "new prompt"); err != nil {
				t.Fatal(err)
			}
			if err := form.Close(); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "http://localhost/api/sessions/"+session.ID+"/messages", &body)
			req.Header.Set("Content-Type", form.FormDataContentType())
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			output := rec.Body.String()
			if rec.Code != http.StatusOK || calls.Load() != 3 || !strings.Contains(output, "event: retry") || strings.Contains(output, "event: error") != overflowAgain || strings.Contains(output, "event: done") == overflowAgain {
				t.Fatalf("status = %d, requests = %d, output = %s", rec.Code, calls.Load(), output)
			}
			loaded, err := history.Load(session.ID)
			if err != nil {
				t.Fatal(err)
			}
			counts := map[string]int{}
			for _, entry := range loaded.Pi.ActiveBranch() {
				counts[entry.Type]++
			}
			if counts["compaction"] != 1 || counts["context_edit"] != 1 {
				t.Fatalf("unexpected persisted entries: %v", counts)
			}
		})
	}
}

func TestWebChatThinkingSetting(t *testing.T) {
	history := store.Store{Root: t.TempDir(), Enabled: true}
	var received chat.Thinking
	var persisted chat.Thinking
	backend := backendFunc(func(_ context.Context, req chat.Request, _ func(string)) chat.Result {
		received = req.Thinking
		return chat.Result{Text: "reply", StopReason: "end_turn"}
	})
	server := &Server{
		History:  history,
		Backend:  backend,
		Model:    "test-model",
		Thinking: chat.ThinkingAuto,
		UpdateThinking: func(mode chat.Thinking) error {
			persisted = mode
			return nil
		},
	}
	handler := server.Handler()
	settings := httptest.NewRecorder()
	handler.ServeHTTP(settings, httptest.NewRequest(http.MethodGet, "http://localhost/api/settings", nil))
	if !strings.Contains(settings.Body.String(), "\"thinking\":\"auto\"") {
		t.Fatalf("initial thinking setting missing: %s", settings.Body.String())
	}
	updated := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPatch, "http://localhost/api/settings", strings.NewReader(`{"thinking":"on"}`))
	request.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(updated, request)
	if updated.Code != http.StatusOK || persisted != chat.ThinkingOn || server.Thinking != chat.ThinkingOn {
		t.Fatalf("thinking update failed: code=%d persisted=%q active=%q body=%s", updated.Code, persisted, server.Thinking, updated.Body.String())
	}
	created := httptest.NewRecorder()
	handler.ServeHTTP(created, httptest.NewRequest(http.MethodPost, "http://localhost/api/sessions", nil))
	var session sessionView
	if err := json.Unmarshal(created.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("message", "thinking prompt"); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	message := httptest.NewRequest(http.MethodPost, "/api/sessions/"+session.ID+"/messages", &body)
	message.Host = "localhost"
	message.Header.Set("Content-Type", form.FormDataContentType())
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, message)
	if response.Code != http.StatusOK || received != chat.ThinkingOn {
		t.Fatalf("request did not use selected thinking mode: code=%d thinking=%q", response.Code, received)
	}
	invalid := httptest.NewRecorder()
	bad := httptest.NewRequest(http.MethodPatch, "http://localhost/api/settings", strings.NewReader(`{"thinking":"invalid"}`))
	bad.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(invalid, bad)
	if invalid.Code != http.StatusBadRequest || server.Thinking != chat.ThinkingOn {
		t.Fatalf("invalid thinking update was accepted: code=%d active=%q", invalid.Code, server.Thinking)
	}
}

func TestWebChatFlashModeIsHoshiOnlyAndPersisted(t *testing.T) {
	var persisted bool
	server := &Server{
		Model:    "test-model",
		Thinking: chat.ThinkingAuto,
		UpdateFlashMode: func(enabled bool) error {
			persisted = enabled
			return nil
		},
	}
	handler := server.Handler()
	request := httptest.NewRequest(http.MethodPatch, "http://localhost/api/settings", strings.NewReader(`{"flash_mode":true}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !persisted || !server.FlashMode {
		t.Fatalf("flash mode was not enabled and persisted: status=%d persisted=%t active=%t", response.Code, persisted, server.FlashMode)
	}

	prior := store.Turn{User: "earlier question", Assistant: "earlier answer", Status: "complete"}
	session := store.Session{ID: "hoshi-session", Model: "test-model", Turns: []store.Turn{prior}}
	_, flashRequest, _ := server.conversationRequest(session, "new question", nil)
	if len(flashRequest.History) != 0 || flashRequest.Text != "new question" {
		t.Fatalf("flash request included old context: history=%d text=%q", len(flashRequest.History), flashRequest.Text)
	}
	if flashRequest.Thinking != chat.ThinkingOff || !strings.Contains(flashRequest.System, "Please answer concisely and directly") {
		t.Fatalf("flash request did not disable thinking and request concise output: thinking=%q system=%q", flashRequest.Thinking, flashRequest.System)
	}
	server.FlashMode = false
	_, normalRequest, _ := server.conversationRequest(session, "follow-up", nil)
	if len(normalRequest.History) != 1 {
		t.Fatalf("normal request lost conversation history: %d", len(normalRequest.History))
	}
	server.FlashMode = true
	manager, err := pisession.InMemory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.AppendMessage(pimsg.UserMessage("existing Pi context", nil, 1)); err != nil {
		t.Fatal(err)
	}
	piSession := store.Session{ID: "pi-session", Model: "test-model", Pi: manager}
	_, piRequest, _ := server.conversationRequest(piSession, "Pi prompt", nil)
	if len(piRequest.History) != 0 || len(piRequest.Context) == 0 {
		t.Fatalf("flash mode altered Pi context: history=%d context=%d", len(piRequest.History), len(piRequest.Context))
	}
	hoshiPi, err := pisession.InMemory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hoshiPi.AppendMessage(pimsg.UserMessage("previous Hoshi prompt", nil, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := hoshiPi.AppendCustom("hoshi:session", nil); err != nil {
		t.Fatal(err)
	}
	hoshiPiSession := store.Session{ID: "hoshi-pi-session", Model: "test-model", Pi: hoshiPi}
	_, hoshiPiRequest, piConversation := server.conversationRequest(hoshiPiSession, "fresh Hoshi prompt", nil)
	if piConversation == nil || len(hoshiPiRequest.Context) != 0 || hoshiPiRequest.ProjectContext != nil {
		t.Fatalf("flash mode retained Hoshi Pi-format context: conversation=%t context=%d project=%t", piConversation != nil, len(hoshiPiRequest.Context), hoshiPiRequest.ProjectContext != nil)
	}
	if hoshiPiRequest.Thinking != chat.ThinkingOff || !strings.Contains(hoshiPiRequest.System, "Please answer concisely and directly") {
		t.Fatalf("flash mode did not apply concise output to Hoshi Pi-format session: thinking=%q system=%q", hoshiPiRequest.Thinking, hoshiPiRequest.System)
	}
}

func TestWebChatToolCallsAvailableInHoshiAndPiSessions(t *testing.T) {
	history := store.Store{Root: t.TempDir(), Enabled: true}
	session := history.New("Tool trace", "test-model")
	if err := history.State(&session); err != nil {
		t.Fatal(err)
	}
	arguments := fmt.Sprintf("{%q:%q}", "path", "secret.txt")
	turn := store.Turn{
		User: "inspect this", Assistant: "Done.", Status: "complete",
		ToolRounds: []store.ToolRound{{Text: "Searching files", Calls: []store.ToolCallTrace{{ID: "call-1", Name: "read_file", Arguments: arguments, Result: "file contents"}}}},
	}
	if err := history.SaveTurn(&session, turn, nil); err != nil {
		t.Fatal(err)
	}
	server := &Server{History: history}
	handler := server.Handler()
	read := func(id string) sessionView {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://localhost/api/sessions/"+id, nil))
		if response.Code != http.StatusOK {
			t.Fatalf("load session %s: status=%d body=%s", id, response.Code, response.Body.String())
		}
		var view sessionView
		if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		return view
	}
	view := read(session.ID)
	if len(view.Turns) != 1 || len(view.Turns[0].ToolRounds) != 1 || view.Turns[0].ToolRounds[0].Calls[0].Arguments != arguments {
		t.Fatalf("Hoshi tool details missing: %+v", view.Turns)
	}
	if len(view.Turns[0].Segments) != 3 || view.Turns[0].Segments[0].Kind != "text" || view.Turns[0].Segments[0].Text != "Searching files" || view.Turns[0].Segments[1].Kind != "tools" || len(view.Turns[0].Segments[1].Calls) != 1 || view.Turns[0].Segments[2].Kind != "text" || view.Turns[0].Segments[2].Text != "Done." {
		t.Fatalf("Hoshi tool segments are not interleaved: %+v", view.Turns[0].Segments)
	}
	server.PiSessionsEnabled = true
	server.LoadPiSession = func(id string) (store.Session, error) {
		if id != "source" {
			return store.Session{}, os.ErrNotExist
		}
		return store.Session{ID: "pi-source", Name: "Pi trace", Model: "test-model", Turns: []store.Turn{turn}}, nil
	}
	piView := read("pi-source")
	if piView.Source != "pi" || len(piView.Turns) != 1 || len(piView.Turns[0].ToolRounds) != 1 {
		t.Fatalf("Pi tool details missing: %+v", piView)
	}
	if len(piView.Turns[0].Segments) != 3 || piView.Turns[0].Segments[1].Kind != "tools" {
		t.Fatalf("Pi tool segments are not interleaved: %+v", piView.Turns[0].Segments)
	}
}

func TestWebChatPiToolSegmentsInterleaveTextAndTools(t *testing.T) {
	manager, err := pisession.InMemory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{
		`{"type":"message","id":"u","timestamp":"2026-12-13T10:00:00Z","message":{"role":"user","content":"fix it"}}`,
		`{"type":"message","id":"a1","parentId":"u","timestamp":"2026-12-13T10:00:01Z","message":{"role":"assistant","content":[{"type":"text","text":"first check"},{"type":"toolCall","id":"call1","name":"read","arguments":{"path":"a.go"}}],"stopReason":"toolUse"}}`,
		`{"type":"message","id":"r1","parentId":"a1","timestamp":"2026-12-13T10:00:02Z","message":{"role":"toolResult","toolCallId":"call1","content":"package main"}}`,
		`{"type":"message","id":"a2","parentId":"r1","timestamp":"2026-12-13T10:00:03Z","message":{"role":"assistant","content":[{"type":"text","text":"now edit"},{"type":"toolCall","id":"call2","name":"edit","arguments":{"path":"a.go"}}],"stopReason":"toolUse"}}`,
		`{"type":"message","id":"r2","parentId":"a2","timestamp":"2026-12-13T10:00:04Z","message":{"role":"toolResult","toolCallId":"call2","content":"edited","details":{"diff":"@@ -1 +1 @@\n-old\n+new"}}}`,
		`{"type":"message","id":"a3","parentId":"r2","timestamp":"2026-12-13T10:00:05Z","message":{"role":"assistant","content":"all done","stopReason":"stop"}}`,
	} {
		if err := manager.AppendPreserving([]byte(entry)); err != nil {
			t.Fatal(err)
		}
	}
	projected := store.PiSessionView(manager)
	if len(projected.Turns) != 1 {
		t.Fatalf("projected turns: %+v", projected.Turns)
	}
	view := makeTurnView("pi-source", 0, projected.Turns[0])
	if len(view.Segments) != 5 {
		t.Fatalf("expected 5 interleaved segments, got %+v", view.Segments)
	}
	for i, want := range []struct{ kind, text string }{
		{"text", "first check"}, {"tools", ""}, {"text", "now edit"}, {"tools", ""}, {"text", "all done"},
	} {
		if view.Segments[i].Kind != want.kind || (want.text != "" && view.Segments[i].Text != want.text) {
			t.Fatalf("segment %d = %+v, want %+v", i, view.Segments[i], want)
		}
	}
	if len(view.Segments[1].Calls) != 1 || view.Segments[1].Calls[0].Result != "package main" {
		t.Fatalf("read tool not attached to its text: %+v", view.Segments[1])
	}
	if len(view.Segments[3].Calls) != 1 || view.Segments[3].Calls[0].Preview != "@@ -1 +1 @@\n-old\n+new" {
		t.Fatalf("edit diff not attached to its text: %+v", view.Segments[3])
	}
}

func TestWebChatModelCatalogFavoritesAndDynamicRouting(t *testing.T) {
	history := store.Store{Root: t.TempDir(), Enabled: true}
	var usedBackend, usedModel, favKey, startedKey string
	var favVal bool
	defaultB := backendFunc(func(_ context.Context, req chat.Request, _ func(string)) chat.Result {
		usedBackend, usedModel = "default", req.Model
		return chat.Result{Text: "from default", StopReason: "end_turn"}
	})
	magpieB := backendFunc(func(_ context.Context, req chat.Request, _ func(string)) chat.Result {
		usedBackend, usedModel = "magpie", req.Model
		return chat.Result{Text: "from magpie", StopReason: "end_turn"}
	})
	runningFalse := false
	server := &Server{
		History: history,
		Backend: defaultB,
		Model:   "mlx-community/Qwen4-35B-A3B-6bit",
		ListCatalog: func(context.Context) ([]ModelEntry, error) {
			return []ModelEntry{
				{Key: "pi:splash-local:mlx-community/Qwen4-35B-A3B-6bit", ID: "mlx-community/Qwen4-35B-A3B-6bit", Provider: "splash-local", ContextWindow: 524288, MaxTokens: 32768, FavoriteKey: "fav-qwen", Current: true, Local: true, Running: &runningFalse, CanAutoStart: true},
				{Key: "pi:magpie:codex/gpt-6-sol", ID: "codex/gpt-6-sol", Provider: "magpie", ContextWindow: 200000, MaxTokens: 16384, FavoriteKey: "fav-gpt"},
			}, nil
		},
		ResolveModel: func(_ context.Context, model, key string) (ResolvedModel, error) {
			if key == "pi:magpie:codex/gpt-6-sol" || model == "codex/gpt-6-sol" {
				return ResolvedModel{Key: "pi:magpie:codex/gpt-6-sol", Model: "codex/gpt-6-sol", Provider: "magpie", API: "openai-completions", Backend: magpieB, ContextWindow: 200000}, nil
			}
			return ResolvedModel{Key: "pi:splash-local:mlx-community/Qwen4-35B-A3B-6bit", Model: "mlx-community/Qwen4-35B-A3B-6bit", Provider: "splash-local", API: "openai-completions", Backend: defaultB, ContextWindow: 524288, Local: true, Running: false, CanAutoStart: true}, nil
		},
		ToggleFavoriteModel: func(k string, fav bool) error {
			favKey, favVal = k, fav
			return nil
		},
		EnsureLocalModel: func(_ context.Context, _ string, key string) (bool, string, error) {
			startedKey = key
			return true, "started via LaunchAgent", nil
		},
	}
	h := server.Handler()

	// 1. GET /api/models exposes rich catalog
	modelsRec := httptest.NewRecorder()
	h.ServeHTTP(modelsRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/models", nil))
	if modelsRec.Code != http.StatusOK || !strings.Contains(modelsRec.Body.String(), `"context_window":524288`) || !strings.Contains(modelsRec.Body.String(), `"magpie"`) {
		t.Fatalf("GET /api/models = %d %s", modelsRec.Code, modelsRec.Body.String())
	}

	// 2. POST /api/models/favorite toggles shared favorite
	favReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/models/favorite", strings.NewReader(`{"favorite_key":"fav-qwen","favorite":true}`))
	favReq.Header.Set("Content-Type", "application/json")
	favRec := httptest.NewRecorder()
	h.ServeHTTP(favRec, favReq)
	if favRec.Code != http.StatusOK || favKey != "fav-qwen" || !favVal {
		t.Fatalf("favorite failed: %d key=%q val=%t", favRec.Code, favKey, favVal)
	}

	// 3. POST /api/models/start triggers local auto-start
	startReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/models/start", strings.NewReader(`{"model":"mlx-community/Qwen4-35B-A3B-6bit","key":"pi:splash-local:mlx-community/Qwen4-35B-A3B-6bit"}`))
	startReq.Header.Set("Content-Type", "application/json")
	startRec := httptest.NewRecorder()
	h.ServeHTTP(startRec, startReq)
	if startRec.Code != http.StatusOK || startedKey != "pi:splash-local:mlx-community/Qwen4-35B-A3B-6bit" {
		t.Fatalf("local start failed: %d startedKey=%q body=%s", startRec.Code, startedKey, startRec.Body.String())
	}

	// 4. Switching session to magpie dynamically routes chat message to magpie backend
	created := httptest.NewRecorder()
	h.ServeHTTP(created, httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/sessions", nil))
	var sess sessionView
	if err := json.Unmarshal(created.Body.Bytes(), &sess); err != nil {
		t.Fatal(err)
	}
	swReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/sessions/"+sess.ID+"/model", strings.NewReader(`{"model":"codex/gpt-6-sol","key":"pi:magpie:codex/gpt-6-sol"}`))
	swReq.Header.Set("Content-Type", "application/json")
	swRec := httptest.NewRecorder()
	h.ServeHTTP(swRec, swReq)
	if swRec.Code != http.StatusOK || !strings.Contains(swRec.Body.String(), `"provider":"magpie"`) {
		t.Fatalf("switch model failed: %d %s", swRec.Code, swRec.Body.String())
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	_ = form.WriteField("message", "hi magpie")
	_ = form.Close()
	msgReq := httptest.NewRequest(http.MethodPost, "/api/sessions/"+sess.ID+"/messages", &body)
	msgReq.Host = "127.0.0.1"
	msgReq.Header.Set("Content-Type", form.FormDataContentType())
	msgRec := httptest.NewRecorder()
	h.ServeHTTP(msgRec, msgReq)
	if msgRec.Code != http.StatusOK || usedBackend != "magpie" || usedModel != "codex/gpt-6-sol" {
		t.Fatalf("dynamic backend routing failed: code=%d backend=%q model=%q", msgRec.Code, usedBackend, usedModel)
	}
}

func TestWebChatStreamsAndPersistsThinkingAndWorkspaceFreeNewSession(t *testing.T) {
	history := store.Store{Root: t.TempDir(), Enabled: true}
	backend := backendFunc(func(_ context.Context, req chat.Request, onText func(string)) chat.Result {
		if req.OnThinking != nil {
			req.OnThinking("Step 1: analyze the question.\n")
			req.OnThinking("Step 2: formulate answer.")
		}
		onText("Here is the final answer.")
		return chat.Result{Text: "Here is the final answer.", StopReason: "end_turn"}
	})
	s := &Server{History: history, Backend: backend, Model: "qwen4", Thinking: chat.ThinkingOn}
	h := s.Handler()

	// 1. WebChat new session has no inherited daemon workspace.
	created := httptest.NewRecorder()
	h.ServeHTTP(created, httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/sessions", nil))
	var sess sessionView
	if err := json.Unmarshal(created.Body.Bytes(), &sess); err != nil {
		t.Fatal(err)
	}
	if sess.Workspace != "" {
		t.Fatalf("new WebChat session should have empty workspace, got %q", sess.Workspace)
	}

	// 2. Streaming emits event: thinking before event: delta and persists thinking in turn.
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	_ = form.WriteField("message", "explain recursion")
	_ = form.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/sessions/"+sess.ID+"/messages", &body)
	req.Host = "127.0.0.1"
	req.Header.Set("Content-Type", form.FormDataContentType())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "event: thinking") || !strings.Contains(rec.Body.String(), "Step 1: analyze") {
		t.Fatalf("thinking SSE missing: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 3. Reloading session returns Thinking and ThinkingHTML.
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/sessions/"+sess.ID, nil))
	var loaded sessionView
	if err := json.Unmarshal(getRec.Body.Bytes(), &loaded); err != nil {
		t.Fatal(err)
	}
	if len(loaded.Turns) != 1 || !strings.Contains(loaded.Turns[0].Thinking, "Step 2: formulate answer.") || !strings.Contains(loaded.Turns[0].ThinkingHTML, "<p>") {
		t.Fatalf("persisted thinking missing on reload: %+v", loaded.Turns)
	}
}

func TestWebChatRegeneratePersonaAndMarkdownEnhancements(t *testing.T) {
	history := store.Store{Root: t.TempDir(), Enabled: true}
	var lastSystem string
	callNum := 0
	backend := backendFunc(func(_ context.Context, req chat.Request, onText func(string)) chat.Result {
		lastSystem = req.System
		callNum++
		reply := fmt.Sprintf("reply %d to %s", callNum, req.Text)
		onText(reply)
		return chat.Result{Text: reply, StopReason: "end_turn"}
	})
	h := (&Server{History: history, Backend: backend, Model: "test-model", System: "base sys"}).Handler()

	// 1. Create session with persona preset
	createReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/sessions", strings.NewReader(`{"system":"Speak Japanese","system_label":"日语教练"}`))
	createReq.Header.Set("Content-Type", "application/json")
	createRec := httptest.NewRecorder()
	h.ServeHTTP(createRec, createReq)
	var sess sessionView
	if err := json.Unmarshal(createRec.Body.Bytes(), &sess); err != nil {
		t.Fatal(err)
	}
	if sess.System != "Speak Japanese" || sess.SystemLabel != "日语教练" {
		t.Fatalf("persona not persisted on create: %+v", sess)
	}

	send := func(msg, fromTurn string) {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		_ = form.WriteField("message", msg)
		if fromTurn != "" {
			_ = form.WriteField("from_turn", fromTurn)
		}
		_ = form.Close()
		req := httptest.NewRequest(http.MethodPost, "/api/sessions/"+sess.ID+"/messages", &body)
		req.Host = "127.0.0.1"
		req.Header.Set("Content-Type", form.FormDataContentType())
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("send failed: %d %s", rec.Code, rec.Body.String())
		}
	}

	send("first prompt", "")
	if !strings.Contains(lastSystem, "base sys") || !strings.Contains(lastSystem, "Speak Japanese") {
		t.Fatalf("system prompt not injected: %q", lastSystem)
	}
	send("second prompt", "")

	// 2. Edit & resend from turn 0 truncates stale turns
	send("edited first", "0")
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/sessions/"+sess.ID, nil))
	var loaded sessionView
	if err := json.Unmarshal(getRec.Body.Bytes(), &loaded); err != nil {
		t.Fatal(err)
	}
	if len(loaded.Turns) != 1 || loaded.Turns[0].User != "edited first" || loaded.Turns[0].Assistant != "reply 3 to edited first" {
		t.Fatalf("from_turn truncate failed: %+v", loaded.Turns)
	}

	// 3. Markdown external links open in new tab & tables wrapped in .table-wrap
	mdHTML := renderMarkdown("Visit [Hoshi](https://example.com/hoshi)\n\n| A | B |\n|---|---|\n| 1 | 2 |")
	if !strings.Contains(mdHTML, `target="_blank" rel="noopener noreferrer"`) {
		t.Fatalf("external link missing target=_blank: %s", mdHTML)
	}
	if !strings.Contains(mdHTML, `<div class="table-wrap"><table>`) {
		t.Fatalf("table missing .table-wrap: %s", mdHTML)
	}
}
