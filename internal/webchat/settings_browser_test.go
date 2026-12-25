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

func TestWebToolCallsBrowser(t *testing.T) {
	script := `(async()=>{
 const assert=(ok,label)=>{if(!ok)throw Error(label)};
 await browserWait(()=>conversations.some(s=>s.id==='local'),'conversation loaded');
 const toggleRect=$('expandToolCalls').getBoundingClientRect();
 assert(toggleRect.left>=0&&toggleRect.right<=innerWidth,'top checkbox fits viewport');
 await openSession('local');
 const article=messageList.querySelector('article.msg');
 const kindOf=el=>el.classList.contains('assistant')?'text':el.classList.contains('tool-group')?'tools':'';
 const order=[...article.children].map(kindOf).filter(Boolean).join(',');
 assert(order==='text,tools,text,tools,text','assistant text and tools must interleave: '+order);
 const cards=[...article.querySelectorAll('.tool-card')];
 assert(cards.length===5&&cards.every(c=>!c.open),'tool cards start folded');
 const toggle=$('expandToolCalls');
 toggle.checked=true;toggle.dispatchEvent(new Event('change'));
 await browserWait(()=>cards.every(c=>c.open),'top checkbox expands all tool cards');
 const card=name=>article.querySelector('.tool-card[data-tool="'+name+'"]');
 const ls=card('ls'),read=card('read'),edit=card('edit'),bash=card('bash'),grep=card('grep');
 assert(ls.textContent.includes('app.go')&&ls.textContent.includes('util.go'),'ls shows directory entries');
 assert(read.textContent.includes('package main'),'read shows file contents');
 assert(edit.querySelector('.diff-add')&&edit.querySelector('.diff-del')&&edit.textContent.includes('+func main')&&edit.textContent.includes('-func main'),'edit shows diff lines');
 assert(bash.querySelector('.tool-command-box')?.textContent.includes('go test ./...')&&bash.textContent.includes('ok github.com/x/y'),'bash shows command and output');
 assert(grep.textContent.includes('src/app.go:2:func main()'),'grep shows result lines');
 assert(cards.every(c=>{const r=c.getBoundingClientRect();return r.left>=0&&r.right<=innerWidth+0.5}),'tool cards fit viewport');
 toggle.checked=false;toggle.dispatchEvent(new Event('change'));
 assert(cards.every(c=>!c.open),'unchecking folds all tool cards');
 edit.querySelector('summary').click();
 await browserWait(()=>edit.open,'user can manually open one tool card');
 assert(cards.filter(c=>c.open).length===1,'manual expansion affects only the chosen card');
 drawTranscript(activeSession,false);
 await browserWait(()=>messageList.querySelector('.tool-card[data-tool="edit"]')?.open,'manual expansion survives redraw');
 const redrawn=messageList.querySelector('article.msg');
 assert(!toggle.checked&&[...redrawn.querySelectorAll('.tool-card')].filter(c=>c.open).length===1,'redraw keeps the same single card open');
})()`
	asJSON := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	handler := webChatBrowserPage(script, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{"language": "en", "thinking": "auto"})
		case "/api/sessions":
			_ = json.NewEncoder(w).Encode([]map[string]string{{"id": "local", "name": "Tool session"}})
		case "/api/sessions/local":
			segments := []any{
				map[string]any{"kind": "text", "text": "先看看目录", "html": "<p>先看看目录</p>"},
				map[string]any{"kind": "tools", "calls": []any{
					map[string]any{"id": "ls-1", "name": "ls", "arguments": asJSON(map[string]string{"path": "src"}), "result": "app.go\nutil.go"},
				}},
				map[string]any{"kind": "text", "text": "再看文件", "html": "<p>再看文件</p>"},
				map[string]any{"kind": "tools", "calls": []any{
					map[string]any{"id": "read-1", "name": "read", "arguments": asJSON(map[string]string{"path": "src/app.go"}), "result": "package main\nfunc main() {}"},
					map[string]any{"id": "edit-1", "name": "edit", "arguments": asJSON(map[string]string{"path": "src/app.go"}), "preview": "@@ -1 +1 @@\n-func main() {}\n+func main() { println() }", "result": "Edited src/app.go"},
					map[string]any{"id": "bash-1", "name": "bash", "arguments": asJSON(map[string]string{"command": "go test ./..."}), "result": "ok github.com/x/y 0.01s"},
					map[string]any{"id": "grep-1", "name": "grep", "arguments": asJSON(map[string]string{"pattern": "main", "path": "src"}), "result": "src/app.go:2:func main()"},
				}},
				map[string]any{"kind": "text", "text": "完成了", "html": "<p>完成了</p>"},
			}
			turn := map[string]any{"user": "inspect this", "assistant": "完成了", "assistant_html": "<p>完成了</p>", "model": "test-model", "segments": segments}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "local", "name": "Tool session", "model": "test-model", "turns": []any{turn}})
		case "/api/folders":
			_ = json.NewEncoder(w).Encode([]string{})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{})
		}
	}))
	for _, size := range []struct{ width, height int }{{1280, 800}, {390, 844}} {
		t.Run(fmt.Sprintf("%dx%d", size.width, size.height), func(t *testing.T) {
			runBrowserPage(t, "/page", size.width, size.height, handler)
		})
	}
}

func TestWebSettingsLanguagesAndThemesBrowser(t *testing.T) {
	var modelChanged atomic.Bool
	script := `(async()=>{
 const assert=(ok,label)=>{if(!ok)throw Error(label)};
 const name=id=>$(id).getAttribute('aria-label');
 const background=el=>getComputedStyle(el).backgroundColor;
 const theme=()=>document.documentElement.dataset.theme;
 const choose=(id,value)=>{
   $(id+'Button').click();
   const menu=$(id+'Options');
   const rect=menu.getBoundingClientRect();
   assert(menu.matches(':popover-open')&&rect.left>=0&&rect.right<=innerWidth&&rect.top>=0&&rect.bottom<=innerHeight,id+' custom menu fits');
   const option=[...menu.querySelectorAll('[role=option]')][value];
   const r=option.getBoundingClientRect();
   assert(option.contains(document.elementFromPoint(r.left+r.width/2,r.top+r.height/2)),id+' option is clickable');
   option.click();
   assert(!menu.matches(':popover-open')&&document.activeElement===$(id+'Button'),id+' dismisses and returns focus');
 };
 await browserWait(()=>conversations.some(s=>s.id==='local')&&!$('modelSelectButton').disabled,'settings and conversations loaded');
 await openSession('local');
 if(sessionStorage.getItem('settings-reload')){
   assert(theme()==='dark'&&document.documentElement.lang==='ja','theme and language survive page reload');
   return;
 }
 assert(theme()==='dark'&&document.documentElement.lang==='en','invalid preferences use valid defaults');
 const model=$('modelSelectButton');
 const key=(el,key)=>el.dispatchEvent(new KeyboardEvent('keydown',{key,bubbles:true,cancelable:true}));
 model.focus();key(model,'ArrowDown');
 assert($('modelSelectOptions').matches(':popover-open'),'keyboard opens custom model menu');
 key(document.activeElement,'End');
 assert(document.activeElement.textContent==='two','keyboard moves to last option');
 key(document.activeElement,'Escape');
 assert(document.activeElement===model&&!$('modelSelectOptions').matches(':popover-open'),'Escape dismisses custom model menu');
 choose('modelSelect',1);
 await browserWait(()=>$('modelSelectButton').textContent.trim()==='two','model action is persisted by API');
 await addFiles([new File(['text'],'file.txt')]);
 $('topMore').click();
 document.querySelector('.floating-menu [role=menuitem]:last-child').click();
 const pop=$('settingsPop'), workspace=document.querySelector('.workspace');
 const popRect=pop.getBoundingClientRect();
 assert(Math.abs(popRect.left+popRect.width/2-innerWidth/2)<1&&Math.abs(popRect.top+popRect.height/2-innerHeight/2)<1,'settings dialog is centered');
 document.querySelector('[data-settings-tab="model"]').click();
 choose('settingsThinking',1);
 assert($('settingsThinkingButton').textContent==='On','thinking mode selection');
 choose('settingsThinking',0);
 document.querySelector('[data-settings-tab="general"]').click();
 const backgrounds=()=>[workspace,pop,document.querySelector('.assistant pre')].map(background);
 for(const [index,language,refresh,moreOptions,toggle,remove,light,dark,voiceClose] of [
   [0,'zh-CN','刷新会话','更多选项','切换侧栏','移除附件','浅色','深色','关闭'],
   [1,'en','Refresh sessions','More options','Toggle sidebar','Remove attachment','Light','Dark','Close'],
   [2,'ja','会話を更新','その他のオプション','サイドバーを切り替える','添付ファイルを削除','ライト','ダーク','閉じる']
 ]){
   choose('settingsLanguage',index);
   assert(document.documentElement.lang===language&&!pop.hidden,'settings language '+language);
   assert(name('sidebarRefresh')===refresh&&$('railRefresh').title===refresh&&name('topMore')===moreOptions&&name('railMore')===moreOptions&&name('toggle')===toggle&&name('voiceClose')===voiceClose,'localized control names '+language);
   assert(name('search')===$('search').placeholder&&$('files').querySelector('button').getAttribute('aria-label')===remove+': file.txt','existing attachment and search labels '+language);
   choose('settingsTheme',0);
   assert(theme()==='light'&&getComputedStyle(document.documentElement).colorScheme==='light'&&$('settingsThemeButton').textContent===light,'light theme '+language);
   const lightColors=backgrounds();
   choose('settingsTheme',1);
   assert(theme()==='dark'&&getComputedStyle(document.documentElement).colorScheme==='dark'&&$('settingsThemeButton').textContent===dark,'dark theme '+language);
   assert(backgrounds().every((color,i)=>color!==lightColors[i]),'theme colors for workspace, settings and code '+language);
 }
 const checkbox=$('settingsHideUntitled');checkbox.click();
 assert(checkbox.checked&&$('hideUntitled').checked&&getComputedStyle(checkbox).appearance==='none','custom checkbox keeps semantic state');
 $('settingsClose').click();
 const rename=askDialog('Dialog','');const dialog=document.querySelector('.dialog-box');
 assert(background(dialog)===background(pop),'dialog uses the dark surface');
 dialog.querySelector('.attach').click();await rename;
 sessionStorage.setItem('settings-reload','1');location.reload();
 await new Promise(()=>{});
 })()`
	handler := webChatBrowserPage(script, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/settings":
			_, _ = io.WriteString(w, `{"language":"en"}`)
		case "/api/sessions":
			_, _ = io.WriteString(w, `[{"id":"local","name":"Example"}]`)
		case "/api/sessions/local":
			model := "one"
			if modelChanged.Load() {
				model = "two"
			}
			_, _ = io.WriteString(w, `{"id":"local","model":"`+model+`","turns":[{"user":"hello","assistant_html":"<pre><code>code</code></pre>"}]}`)
		case "/api/sessions/local/model":
			modelChanged.Store(true)
			_, _ = io.WriteString(w, `{}`)
		case "/api/models":
			_, _ = io.WriteString(w, `{"installed":["one","two"],"current":"one"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	runBrowserPage(t, "/page", 390, 844, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/page" {
			handler.ServeHTTP(w, r)
			return
		}
		seed := `<script>if(!sessionStorage.getItem('settings-reload')){localStorage.setItem('hoshi-web-theme','invalid');localStorage.setItem('hoshi-web-language','constructor')}</script>`
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		html := strings.Replace(page, "<head>", "<head>"+seed, 1)
		_, _ = io.WriteString(w, strings.Replace(html, "</body>", browserScript(script)+"</body>", 1))
	}))
}

func TestRichModelPickerBrowser(t *testing.T) {
	var favToggled atomic.Bool
	script := `(async()=>{
 const assert=(ok,label)=>{if(!ok)throw Error(label)};
 await browserWait(()=>catalogModels.length===2&&!$('modelSelectButton').disabled,'rich catalog loaded');
 const btn=$('modelSelectButton'), menu=$('modelSelectOptions');
 const isHidden=()=>!menu.matches(':popover-open')&&getComputedStyle(menu).display==='none';
 const isShown=()=>menu.matches(':popover-open')&&getComputedStyle(menu).display==='flex';

 // 1. Open and dismiss via Escape from search input
 btn.click();
 assert(isShown(),'opens rich model picker');
 const search=menu.querySelector('.mp-search');
 assert(document.activeElement===search,'focuses search input');
 search.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true,cancelable:true}));
 assert(isHidden(),'Escape hides model picker completely');

 // 2. Open and dismiss via close button
 btn.click();
 assert(isShown(),'reopens rich model picker');
 menu.querySelector('.mp-close').click();
 assert(isHidden(),'close button hides model picker completely');

 // 3. Open and dismiss via outside pointerdown
 btn.click();
 assert(isShown(),'reopens before outside click');
 document.body.dispatchEvent(new PointerEvent('pointerdown',{bubbles:true}));
 assert(isHidden(),'outside click hides model picker completely');

 // 4. Open and dismiss via toggle click on trigger button
 btn.click();
 assert(isShown(),'reopens before toggle click');
 btn.click();
 assert(isHidden(),'second button click closes model picker');

 // 5. Open, search, favorite, and select via Enter
 btn.click();
 const s2=menu.querySelector('.mp-search');
 s2.value='magpie';
 s2.dispatchEvent(new Event('input'));
 const rows=menu.querySelectorAll('.mp-row');
 assert(rows.length===1,'search filters to magpie');
 rows[0].querySelector('.mp-star').click();
 await browserWait(()=>catalogModels.find(m=>m.id==='codex/gpt-6-sol')?.favorite===true,'star toggles favorite');
 s2.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',bubbles:true,cancelable:true}));
 assert(isHidden(),'Enter selects and hides model picker');
 await browserWait(()=>btn.textContent.trim()==='codex/gpt-6-sol','model switched');
 })()`
	handler := webChatBrowserPage(script, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/settings":
			_, _ = io.WriteString(w, `{"language":"zh"}`)
		case "/api/sessions":
			_, _ = io.WriteString(w, `[]`)
		case "/api/folders":
			_, _ = io.WriteString(w, `[]`)
		case "/api/models":
			_, _ = io.WriteString(w, `{"current":"mlx-community/Qwen4-35B-A3B-6bit","current_key":"pi:splash-local:mlx-community/Qwen4-35B-A3B-6bit","installed":["mlx-community/Qwen4-35B-A3B-6bit","codex/gpt-6-sol"],"models":[{"key":"pi:splash-local:mlx-community/Qwen4-35B-A3B-6bit","id":"mlx-community/Qwen4-35B-A3B-6bit","provider":"splash-local","context_window":524288,"max_tokens":16384,"favorite_key":"fav1","current":true,"local":true,"running":true,"can_auto_start":true},{"key":"pi:magpie:codex/gpt-6-sol","id":"codex/gpt-6-sol","provider":"magpie","context_window":200000,"max_tokens":32768,"favorite_key":"fav2"}]}`)
		case "/api/models/favorite":
			favToggled.Store(true)
			_, _ = io.WriteString(w, `{"favorite_key":"fav2","favorite":true}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	runBrowserPage(t, "/page", 1280, 800, handler)
	if !favToggled.Load() {
		t.Fatal("favorite API was not called")
	}
}
