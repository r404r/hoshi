package webchat

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestLivePiAndWorkspaceIndexBrowser(t *testing.T) {
	var indexCalls, transcriptCalls atomic.Int32
	var workspaceAdded atomic.Bool
	script := `(async()=>{
 const assert=(ok,label)=>{if(!ok)throw Error(label)};
 const listed=label=>$('list').textContent.includes(label);
 const assistant=()=>$('messageList').querySelector('.assistant')?.textContent;
 const counts=()=>api('/fixture/counts');
 await browserWait(()=>listed('Local'),'initial index ready and local session listed');
 assert(document.body.classList.contains('home-mode')&&current==='','starts on home screen');
 await openSession('local');
 assert(current==='local','opened local session');
 assert((await counts()).cached===1,'scan should be followed by a cache-only request');
 const message=$('message'), upload=$('upload');
 message.value='draft to keep';message.setSelectionRange(2,6);
 const files=new DataTransfer();
 const jpeg=await new Promise(resolve=>document.createElement('canvas').toBlob(resolve,'image/jpeg'));
 for(const file of [
   new File(['KEY=value\n'],'Makefile'),
   new File(['hello'],'custom.unknown',{type:'application/octet-stream'}),
   new File([jpeg],'PICTURE.JPG'),
   new File(['GIF89a'],'mislabeled.png',{type:'image/png'}),
   new File([Uint8Array.of(0xff,0x00)],'bad.txt',{type:'text/plain'}),
   new File([Uint8Array.of(0x47,0x49,0x46,0,0xff)],'bad.gif',{type:'image/gif'})
 ])files.items.add(file);
 upload.files=files.files;upload.dispatchEvent(new Event('change'));await fileQueue;
 assert(!upload.accept&&queuedFiles.map(f=>f.name).join(',')==='Makefile,custom.unknown,PICTURE.JPG','attachment validation');
 await browserWait(()=>$('files').querySelector('img')?.naturalWidth>0,'preview loads for JPEG with empty MIME');
 const normalFetch=window.fetch.bind(window);
 const hold=url=>{
   let release, seen=false;
   const gate=new Promise(resolve=>release=resolve);
   window.fetch=(path,options)=>{if(path===url){seen=true;return gate.then(()=>normalFetch(path,options))}return normalFetch(path,options)};
   return {release,seen:()=>seen};
 };
 const models=hold('/api/models');
 const modelLoad=loadModels();
 await openSession('pi-external');
 assert(assistant()==='external reply 1'&&document.body.classList.contains('pi-readonly')&&getComputedStyle($('composer')).display==='none'&&$('send').disabled&&$('attach').disabled&&$('modelSelectButton').disabled&&$('settingsModelButton').disabled,'Pi read-only before models resolve');
 assert(getComputedStyle($('modelSelectButton')).appearance==='none'&&getComputedStyle($('piSessions')).appearance==='none','drawn controls');
 models.release();await modelLoad;
 assert($('modelSelectButton').disabled&&$('settingsModelButton').disabled,'late model load must respect Pi read-only');
 await browserWait(()=>assistant()==='external reply 2','Pi transcript timer');
 assert(message.value==='draft to keep'&&message.selectionStart===2&&message.selectionEnd===6&&queuedFiles.length===3,'live refresh keeps draft, selection and attachments');
 assert((await counts()).index===2,'Pi transcript polling must not refresh workspace index');
 const pendingTranscript=hold('/api/sessions/pi-external');
 const loadingTranscript=refreshTranscript();
 assert(pendingTranscript.seen(),'transcript request in flight');
 await openSession('local');
 pendingTranscript.release();await loadingTranscript;
 assert(current==='local'&&assistant()==='local reply'&&!document.body.classList.contains('pi-readonly')&&getComputedStyle($('composer')).display!=='none'&&!$('modelSelectButton').disabled,'late Pi refresh must not replace local session');
 const pendingPi=hold('/api/sessions/pi-external');
 const openingPi=openSession('pi-external');
 await openSession('local');
 pendingPi.release();await openingPi;
 assert(current==='local'&&!$('send').disabled,'late Pi open must not change local controls');
 const pendingCreate=hold('/api/sessions');
 const creating=create();
 await openSession('pi-external');
 window.fetch=normalFetch;pendingCreate.release();await creating;
 assert(current==='pi-external'&&$('send').disabled,'late new session must not take over navigation');
 await browserWait(()=>listed('Created during test'),'ready index restarts after create');
 await api('/fixture/add-workspace',{method:'POST'});
 await browserWait(()=>listed('Cross-workspace chat'),'index refresh after ready');
 const beforeBackground=await counts();
 Object.defineProperty(document,'hidden',{configurable:true,value:true});
 document.dispatchEvent(new Event('visibilitychange'));
 await new Promise(resolve=>setTimeout(resolve,2300));
 const hidden=await counts();
 assert(hidden.index===beforeBackground.index&&hidden.transcript===beforeBackground.transcript,'background should not poll');
 Object.defineProperty(document,'hidden',{configurable:true,value:false});
 document.dispatchEvent(new Event('visibilitychange'));
 await browserWait(()=>assistant()===('external reply '+(hidden.transcript+1)),'visibility Pi refresh');
 assert((await counts()).index===hidden.index+1,'visibility refreshes list');
 })()`
	var cached, created atomic.Int32
	runBrowserPage(t, "/page", 390, 844, webChatBrowserPage(script, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/settings":
			_, _ = io.WriteString(w, `{"pi_sessions":true}`)
		case "/api/models":
			_, _ = io.WriteString(w, `{"installed":["one","two"],"current":"one"}`)
		case "/api/sessions":
			if r.Method == http.MethodPost {
				created.Add(1)
				_, _ = io.WriteString(w, `{"id":"created"}`)
				return
			}
			if r.URL.Query().Get("refresh") == "0" {
				cached.Add(1)
			}
			if indexCalls.Add(1) == 1 {
				w.Header().Set("X-Hoshi-Index-Status", "scanning")
				_, _ = io.WriteString(w, `[]`)
				return
			}
			var rows = []string{`{"id":"local","name":"Local"}`, `{"id":"pi-external","name":"External Pi","source":"pi"}`}
			if created.Load() != 0 {
				rows = append(rows, `{"id":"created","name":"Created during test"}`)
			}
			if workspaceAdded.Load() {
				rows = append(rows, `{"id":"other","name":"Cross-workspace chat","workspace":"/another/project"}`)
			}
			_, _ = fmt.Fprintf(w, `[%s]`, strings.Join(rows, ","))
		case "/api/sessions/local":
			_, _ = io.WriteString(w, `{"id":"local","name":"Local","turns":[{"user":"local question","assistant":"local reply"}]}`)
		case "/api/sessions/pi-external":
			_, _ = fmt.Fprintf(w, `{"id":"pi-external","name":"External Pi","source":"pi","turns":[{"user":"external question","assistant":"external reply %d"}]}`, transcriptCalls.Add(1))
		case "/fixture/counts":
			_, _ = fmt.Fprintf(w, `{"index":%d,"cached":%d,"transcript":%d}`, indexCalls.Load(), cached.Load(), transcriptCalls.Load())
		case "/fixture/add-workspace":
			workspaceAdded.Store(true)
			_, _ = io.WriteString(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	})))
}

func TestSidebarRedesignBrowser(t *testing.T) {
	var deleted atomic.Int32
	script := `(async()=>{
 const assert=(ok,label)=>{if(!ok)throw Error(label)};
 await browserWait(()=>$('list').textContent.includes('Main Chat')&&$('list').textContent.includes('Pi Chat'),'named sessions loaded');
 if(document.body.classList.contains('collapsed')) $('railExpand').click();
 // 1. Scanning indicator is a tiny inline dot inside .recent-header with zero text
 const dot=$('indexStatus');
 assert(!dot.hidden&&dot.dataset.status==='scanning'&&dot.textContent==='','scanning indicator uses dot with no text');
 assert(dot.closest('.recent-header')!==null&&dot.getBoundingClientRect().height<=10,'dot lives inline inside recent-header');
 // 2. No redundant "其他会话" wrapper when no folders exist; star filter toggle works
 assert(!$('list').textContent.includes('其他会话')&&!$('list').textContent.includes('Unfiled'),'no redundant unfiled header');
 const starBtn=$('starFilterTab');
 assert(starBtn&&starBtn.getBoundingClientRect().width>0&&starBtn.closest('.recent-header')!==null&&starBtn.getAttribute('aria-pressed')==='false','star filter lives in recent-header');
 starBtn.click();
 assert(starBtn.getAttribute('aria-pressed')==='true'&&$('list').textContent.includes('Pi Chat')&&!$('list').textContent.includes('Main Chat'),'star filter filters unpinned sessions');
 starBtn.click();
 assert(starBtn.getAttribute('aria-pressed')==='false'&&$('list').textContent.includes('Main Chat'),'star filter restores sessions');
 // 3. Empty/untitled sessions collapsed in dedicated bucket at bottom & cleanable
 const emptyToggle=document.querySelector('.empty-bucket-header .group-toggle');
 assert(emptyToggle&&emptyToggle.getAttribute('aria-expanded')==='false','empty sessions collapsed by default');
 emptyToggle.click();
 assert(emptyToggle.getAttribute('aria-expanded')==='true'&&document.querySelectorAll('#session-group-empty .item-row').length===2,'empty bucket expands');
 // 4. No Pi fork button anywhere (banner, row actions, or topMore menu)
 await openSession('pi-1');
 assert($('noticeBanner').hidden&&getComputedStyle($('composer')).display==='none','Pi session hides prompt composer');
 $('topMore').click();
 assert(![...document.querySelectorAll('.floating-menu button')].some(b=>/fork|分叉|分岐/i.test(b.textContent)),'topMore has no Pi fork item');
 closeFloatingMenu();
 // 5. Bulk clean empty Hoshi sessions
 document.querySelector('.bucket-clean-btn').click();
 document.querySelector('.dialog-actions button[type=submit]').click();
 await browserWait(()=>!document.querySelector('.empty-bucket-header'),'empty bucket cleaned');
 // 6. Sidebar header actions live in top .side-head and bottom .side-footer is gone
 assert($('sidebarRefresh').closest('.side-head')!==null&&$('sidebarToggle').closest('.side-head')!==null,'sidebar controls live in sidebar header');
 assert(!document.querySelector('.side-footer')&&!$('sideThemeToggle'),'sidebar footer and light button removed');
 // 7. Sent image thumbnail + lightbox and typed file card + preview drawer
 await openSession('h1');
 await browserWait(()=>document.querySelector('.user-img-card img')?.naturalWidth>0,'sent image renders as loaded thumbnail');
 document.querySelector('.user-img-card').click();
 assert(document.querySelector('.img-lightbox img')!==null,'clicking thumbnail opens lightbox');
 document.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true,cancelable:true}));
 assert(!document.querySelector('.img-lightbox'),'Escape closes lightbox');
 const codeCard=document.querySelector('.user-file-card.is-clickable');
 assert(codeCard&&codeCard.querySelector('.file-type-badge.cat-code')&&codeCard.textContent.includes('main.go'),'code file card shows typed icon and filename');
 codeCard.click();
 assert(document.querySelector('.embedded-file-box')?.textContent.includes('package main'),'clicking file card opens preview');
 })()`
	runBrowserPage(t, "/page", 1200, 800, webChatBrowserPage(script, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/settings":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"language":"zh","pi_sessions":true}`)
		case r.URL.Path == "/api/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"installed":["m1"],"current":"m1"}`)
		case r.URL.Path == "/api/folders":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `[]`)
		case r.URL.Path == "/api/sessions":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Hoshi-Index-Status", "scanning")
			rows := []string{
				`{"id":"h1","name":"Main Chat","updated":"2026-12-23T14:00:00Z"}`,
				`{"id":"pi-1","name":"Pi Chat","source":"pi","pinned":true,"updated":"2026-12-23T13:00:00Z"}`,
			}
			if deleted.Load() < 2 {
				rows = append(rows,
					`{"id":"e1","name":"未命名","empty":true,"updated":"2026-12-23T13:50:00Z"}`,
					`{"id":"e2","name":"未命名","empty":true,"updated":"2026-12-23T12:00:00Z"}`,
				)
			}
			_, _ = fmt.Fprintf(w, `[%s]`, strings.Join(rows, ","))
		case r.URL.Path == "/api/sessions/h1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"h1","name":"Main Chat","turns":[{"user":"解释这个\n<file path=\"main.go\">\npackage main\nfunc main() {}\n</file>\n","assistant":"这是图片和 Go 文件的说明。","assistant_html":"<p>这是图片和 Go 文件的说明。</p>","attachments":[{"name":"screenshot.png","format":"png","width":120,"height":80,"size":4096,"url":"/api/sessions/h1/attachments/0/0"}]}]}`)
		case r.URL.Path == "/api/sessions/h1/attachments/0/0":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = io.WriteString(w, `<svg xmlns="http://www.w3.org/2000/svg" width="120" height="80"><rect width="120" height="80" fill="#3b82f6"/></svg>`)
		case r.URL.Path == "/api/sessions/pi-1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"pi-1","name":"Pi Chat","source":"pi","turns":[{"user":"hi","assistant":"hello"}]}`)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/sessions/e"):
			deleted.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"deleted":true}`)
		default:
			http.NotFound(w, r)
		}
	})))
}

func TestWebChatPowerUXBrowser(t *testing.T) {
	var ttsCalled, regenCalled, personaSaved atomic.Int32
	script := `(async()=>{
 const assert=(ok,label)=>{if(!ok)throw Error(label)};
 await browserWait(()=>conversations.some(s=>s.id==='s1')&&catalogModels.length===1,'loaded');
 await openSession('s1');
 // 1. Context ring + Turn minimap
 assert(!$('contextBadge').hidden&&$('ctxPctLabel').textContent.includes('%'),'context badge renders percentage');
 assert(!$('turnMinimap').hidden&&document.querySelectorAll('#turnMinimap .minimap-dot').length===3,'turn minimap renders 3 dots');
 // 2. Offline LaTeX Math + Mermaid SVG + Code Wrap & Fold
 assert(document.querySelector('.math-block .math-frac')!==null,'display LaTeX fraction renders');
 assert(document.querySelector('.math-inline')!==null,'inline LaTeX renders');
 assert(document.querySelector('.mermaid-card svg')!==null,'offline Mermaid SVG renders');
 const foldBtn=document.querySelector('.code-fold-expand');
 assert(foldBtn&&foldBtn.closest('.code-block').classList.contains('is-folded'),'long code block folded by default');
 foldBtn.click();
 assert(!foldBtn.closest('.code-block').classList.contains('is-folded'),'clicking expand unfolds code block');
 // 3. Read Aloud hits /api/voice/preview
 document.querySelector('.turn-speak-btn').click();
 await browserWait(()=>api('/fixture/state').then(s=>s.tts>=1),'read aloud invoked local TTS');
 stopReadAloud();
 // 4. Persona preset modal
 $('personaBtn').click();
 assert(!$('personaModal').hidden,'persona modal opens');
 [...document.querySelectorAll('#personaPresetGrid .preset-card')][1].click();
 $('personaSave').click();
 await browserWait(()=>$('personaModal').hidden&&$('personaBtn').classList.contains('is-active'),'persona saved and active');
 // 5. Shortcuts modal via Ctrl+/
 document.dispatchEvent(new KeyboardEvent('keydown',{key:'/',ctrlKey:true,bubbles:true,cancelable:true}));
 assert(!$('shortcutsModal').hidden,'Ctrl+/ opens shortcuts modal');
 document.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true,cancelable:true}));
 assert($('shortcutsModal').hidden,'Esc closes shortcuts modal');
 // 6. Per-session draft persistence across session switch
 const msg=$('message');
 msg.value='saved draft s1'; msg.dispatchEvent(new Event('input'));
 await openSession('s2');
 assert(msg.value==='','switching to s2 clears s1 draft');
 await openSession('s1');
 assert(msg.value==='saved draft s1','returning to s1 restores draft');
 // 7. Regenerate sends from_turn
 document.querySelector('.turn-regen-btn').click();
 await browserWait(()=>api('/fixture/state').then(s=>s.regen>=1),'regenerate sent from_turn');
 })()`
	longCode := strings.Repeat("fmt.Println(\"line\")\n", 22)
	runBrowserPage(t, "/page", 1280, 820, webChatBrowserPage(script, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/settings":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"language":"zh","voice_available":true}`)
		case r.URL.Path == "/api/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"installed":["m1"],"current":"m1","models":[{"key":"local/m1","id":"m1","name":"M1","provider":"local","context_window":100000,"max_tokens":8192}]}`)
		case r.URL.Path == "/api/folders":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `[]`)
		case r.URL.Path == "/api/sessions":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `[{"id":"s1","name":"Power Chat"},{"id":"s2","name":"Second Chat"}]`)
		case r.URL.Path == "/api/sessions/s1" && r.Method == http.MethodPatch:
			personaSaved.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"s1","name":"Power Chat","system":"coach","system_label":"日语口语教练"}`)
		case r.URL.Path == "/api/sessions/s1":
			w.Header().Set("Content-Type", "application/json")
			html0 := renderMarkdown("Inline $\\alpha + \\beta$ and display:\n\n$$\\frac{a+b}{c}$$\n\n```mermaid\nflowchart LR\nA[Input] --> B[Model]\n```\n\n```go\n" + longCode + "```")
			turns := []map[string]any{
				{"user": "Turn 1", "assistant": "こんにちは！", "assistant_html": html0, "usage": map[string]int{"input_tokens": 8000, "output_tokens": 2000}},
				{"user": "Turn 2", "assistant": "Reply 2", "assistant_html": "<p>Reply 2</p>"},
				{"user": "Turn 3", "assistant": "Reply 3", "assistant_html": "<p>Reply 3</p>", "usage": map[string]int{"input_tokens": 12000, "output_tokens": 2000}},
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "s1", "name": "Power Chat", "model": "m1", "turns": turns})
		case r.URL.Path == "/api/sessions/s2":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"s2","name":"Second Chat","model":"m1","turns":[{"user":"hi","assistant":"yo","assistant_html":"<p>yo</p>"}]}`)
		case r.URL.Path == "/api/sessions/s1/messages" && r.Method == http.MethodPost:
			_ = r.ParseMultipartForm(8 << 20)
			if r.FormValue("from_turn") != "" {
				regenCalled.Add(1)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: delta\ndata: {\"text\":\"Regenerated\",\"html\":\"<p>Regenerated</p>\"}\n\nevent: done\ndata: {}\n\n")
		case r.URL.Path == "/api/voice/preview":
			ttsCalled.Add(1)
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write([]byte("RIFF"))
		case r.URL.Path == "/fixture/state":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"tts":%d,"regen":%d,"persona":%d}`, ttsCalled.Load(), regenCalled.Load(), personaSaved.Load())
		default:
			http.NotFound(w, r)
		}
	})))
}
