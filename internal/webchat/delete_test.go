package webchat

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/testutil"
)

func TestDeleteDuringIndexScanAndBusy(t *testing.T) {
	history := store.Store{Root: t.TempDir(), Enabled: true}
	entered, release := make(chan struct{}), make(chan struct{})
	s := &Server{History: history, ListPiSessions: func() []store.Session {
		select {
		case <-entered:
		default:
			close(entered)
			<-release
		}
		return nil
	}}
	h := s.Handler()
	<-entered
	created := httptest.NewRecorder()
	h.ServeHTTP(created, httptest.NewRequest("POST", "http://localhost/api/sessions", nil))
	var session sessionView
	if err := json.Unmarshal(created.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	value, _ := s.locks.LoadOrStore(session.ID, &sync.Mutex{})
	lock := value.(*sync.Mutex)
	lock.Lock()
	request := func(id string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("DELETE", "http://localhost/api/sessions/"+id, nil))
		return w
	}
	if w := request(session.ID); w.Code != http.StatusConflict {
		t.Fatalf("busy: %d", w.Code)
	}
	lock.Unlock()
	if w := request(session.ID); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for {
		rows, _, status := s.sessionIndexSnapshot("")
		for _, r := range rows {
			if r.ID == session.ID {
				t.Fatal("deleted session reappeared")
			}
		}
		if status == "ready" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("scan timed out")
		}
		time.Sleep(time.Millisecond)
	}
	if w := request(session.ID); w.Code != http.StatusNotFound {
		t.Fatalf("missing: %d", w.Code)
	}
	if w := request("pi-external"); w.Code != http.StatusForbidden {
		t.Fatalf("pi: %d", w.Code)
	}
}

func TestDeleteNestedDuplicatePiSession(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	testutil.CacheDir(t)
	root := t.TempDir()
	history := store.Store{Root: t.TempDir(), PiDir: filepath.Join(root, "nested"), Enabled: true}
	session := history.New("Delete target", "model")
	if err := history.State(&session); err != nil {
		t.Fatal(err)
	}
	if err := session.Pi.SaveEmpty(); err != nil {
		t.Fatal(err)
	}
	path := session.Pi.Path()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	duplicate := filepath.Join(root, "z-copy", "duplicate.jsonl")
	if err := os.MkdirAll(filepath.Dir(duplicate), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(duplicate, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.ResumeProjection(path); !ok {
		t.Fatal("cache projection failed")
	}
	server := &Server{History: store.Store{Root: history.Root, PiDir: root, Enabled: true}}
	selected, err := server.loadSession(session.ID)
	if err != nil || selected.Pi.Path() != path {
		t.Fatalf("unexpected selection: %v", err)
	}
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, httptest.NewRequest("DELETE", "http://localhost/api/sessions/"+session.ID, nil))
	if w.Code != http.StatusConflict || strings.Contains(w.Body.String(), root) {
		t.Fatalf("ambiguous deletion: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("selected file removed: %v", err)
	}
	if _, err := os.Stat(duplicate); err != nil {
		t.Fatalf("duplicate removed: %v", err)
	}
	if _, ok := store.ResumeProjection(path); !ok {
		t.Fatal("selected session no longer resolves from cache")
	}
}

func TestDeleteReportsCacheCleanupFailure(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	cacheRoot := testutil.CacheDir(t)
	history := store.Store{Root: t.TempDir(), PiDir: t.TempDir(), Enabled: true}
	session := history.New("target", "model")
	if err := history.State(&session); err != nil {
		t.Fatal(err)
	}
	if err := session.Pi.SaveEmpty(); err != nil {
		t.Fatal(err)
	}
	path := session.Pi.Path()
	sum := sha256.Sum256([]byte(path))
	cache := filepath.Join(cacheRoot, "hoshi", "resume-v1", hex.EncodeToString(sum[:])+".json")
	if _, ok := store.ResumeProjection(path); !ok {
		t.Fatal("projection failed")
	}
	if err := os.Remove(cache); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(cache, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, "block"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	server := &Server{History: history}
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, httptest.NewRequest("DELETE", "http://localhost/api/sessions/"+session.ID, nil))
	var response map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != http.StatusOK || response["warning"] != "cleanup_failed" {
		t.Fatalf("partial success: %d %s (%v)", w.Code, w.Body.String(), err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("session not deleted: %v", err)
	}
}

func TestDeleteReportsLegacyCleanupFailure(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires Unix directory permissions")
	}
	history := store.Store{Root: t.TempDir(), Enabled: true}
	session := history.New("legacy target", "model")
	if err := history.State(&session); err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(history.Root, session.ID, "blocked")
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocked, "file"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(blocked, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		entries, _ := os.ReadDir(history.Root)
		for _, entry := range entries {
			_ = os.Chmod(filepath.Join(history.Root, entry.Name(), "blocked"), 0700)
		}
	})
	server := &Server{History: history}
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, httptest.NewRequest("DELETE", "http://localhost/api/sessions/"+session.ID, nil))
	var response map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != http.StatusOK || response["warning"] != "cleanup_failed" {
		t.Fatalf("legacy partial success: %d %s (%v)", w.Code, w.Body.String(), err)
	}
	if _, err := os.Stat(filepath.Join(history.Root, session.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("session still visible: %v", err)
	}
}

func TestDeleteBrowser(t *testing.T) {
	chrome, err := findChrome()
	if err != nil {
		t.Skip("Chrome unavailable")
	}
	script := `<script>
(async()=>{try{
 const realFetch=window.fetch;window.fetch=async(...args)=>{const response=await realFetch(...args);if(args[1]?.method==='DELETE'&&response.status===204)return new Response(JSON.stringify({warning:'cleanup_failed'}),{status:200,headers:{'Content-Type':'application/json'}});return response};
 const wait=async f=>{for(let i=0;i<300;i++){if(f())return;await new Promise(r=>setTimeout(r,20))}throw Error('timeout')};
 const openDelete=()=>document.querySelector('.session-delete').click();
 await wait(()=>document.querySelector('.session-menu-trigger'));
 const pi={id:'pi-test.jsonl',name:'Pi source',source:'pi'};
 const saved=[current,activeSession];
 current=pi.id;activeSession=pi;
 document.querySelector('#topMore').click();
 const menu=document.querySelector('.floating-menu');
 if(!menu || !menu.textContent.includes(tr('export')) || menu.querySelector('.menu-danger'))throw Error('Pi top menu');
 closeFloatingMenu();
 if(sessionRow(pi).querySelector('.session-delete') || sessionMenuItems(pi).some(item=>item.danger))throw Error('Pi row');
 [current,activeSession]=saved;
 openDelete(); await wait(()=>document.querySelector('.dialog-box'));
 document.querySelector('.dialog-box .dialog-actions button').click(); if(!document.querySelector('.session-menu-trigger'))throw Error('cancel removed session');
 openDelete(); await wait(()=>document.querySelector('.dialog-box'));
 document.querySelector('.dialog-box .dialog-actions button[type=submit]').click();
 await wait(()=>!document.querySelector('#list').textContent.includes('Browser delete target') && !document.querySelector('#title').textContent.includes('Browser delete target'));
 await wait(()=>document.querySelector('#error').textContent.includes('some files could not be cleaned up'));
 document.body.dataset.browserTest='passed';
 }catch(e){document.body.dataset.browserTest='failed: '+e.message}})();</script>`
	path := filepath.Join(t.TempDir(), "page.html")
	if err := os.WriteFile(path, []byte(strings.Replace(page, "</body>", script+"</body>", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	history := store.Store{Root: t.TempDir(), Enabled: true}
	s := &Server{History: history, PagePath: path, Model: "test"}
	h := s.Handler()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "http://localhost/api/sessions", nil))
	var session sessionView
	if err := json.Unmarshal(w.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	sess, err := history.Load(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	sess.Name = "Browser delete target"
	if err = history.State(&sess); err != nil {
		t.Fatal(err)
	}
	s.invalidateSessionIndex()
	server := httptest.NewServer(h)
	defer server.Close()
	cmd := exec.Command(chrome, "--headless", "--no-sandbox", "--disable-gpu", "--disable-dev-shm-usage", "--user-data-dir="+t.TempDir(), "--virtual-time-budget=10000", "--dump-dom", server.URL)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("chrome: %v %s", err, stderr.String())
	}
	if !bytes.Contains(out, []byte(`data-browser-test="passed"`)) {
		if i := bytes.Index(out, []byte(`data-browser-test="`)); i >= 0 {
			t.Fatalf("browser test failed: %.100s", out[i:])
		}
		t.Fatalf("browser test failed: result missing")
	}
	if _, err = history.Load(session.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("session still exists: %v", err)
	}
}
