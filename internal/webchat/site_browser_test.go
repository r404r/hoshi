package webchat

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSiteLanguagesAndSimulatorBrowser(t *testing.T) {
	root := filepath.Join("..", "..", "site")
	index, err := os.ReadFile(filepath.Join(root, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	script := `(async()=>{
 const assert=(ok,label)=>{if(!ok)throw Error(label)};
 const q=selector=>document.querySelector(selector);
 const requested=new URLSearchParams(location.search).get('lang');
 const lang=['en','ja'].includes(requested)?requested:'zh', expectedLang=lang==='zh'?'zh-CN':lang;
 const themeLabel={zh:'切换和纸 / 墨色主题',en:'Toggle Washi / Sumi theme',ja:'和紙 / 墨テーマを切り替え'}[lang];
 function checkTheme(doc){
   const root=doc.documentElement,button=doc.querySelector('#theme');
   assert(button.getAttribute('aria-label')===themeLabel,'localized theme name');
   assert(['light','dark'].includes(root.dataset.theme),'invalid saved theme fallback');
   const win=doc.defaultView;
   const previous=win.getComputedStyle(doc.body).backgroundColor;
   button.click();
   assert(win.getComputedStyle(doc.body).backgroundColor!==previous,'theme changes computed background');
   assert(button.getAttribute('aria-pressed')===String(root.dataset.theme==='dark'),'theme pressed state');
 }
 const copy={zh:'静谧工具',en:'A quiet instrument',ja:'静かな道具'}[lang];
 assert(document.documentElement.lang===expectedLang&&q('h1').textContent.includes(copy),'localized landing page');
 assert(q('.language a[aria-current="page"]').search==='?lang='+lang,'current language link');
 checkTheme(document);
 location.hash='vim';
 await browserWait(()=>[...document.querySelectorAll('.language a')].every(a=>a.hash==='#vim'),'landing language links keep anchor');
 assert(document.documentElement.scrollWidth<=innerWidth,'landing page overflows at '+innerWidth+'px');

 const click=selector=>{
   const el=q(selector);el.scrollIntoView({behavior:'instant',block:'center'});
   const r=el.getBoundingClientRect();
   const hit=document.elementFromPoint(r.x+r.width/2,r.y+r.height/2);
   assert(el.contains(hit),'control is obscured: '+selector);el.click();
 };
 click('[data-vim="insert"]');
 assert(q('#tuiModeBadge').textContent==='INSERT','Vim insert mode preview');
 click('[data-vim="cmd"]');
 assert(q('#tuiModeBadge').textContent==='COMMAND','Vim command mode preview');
 click('[data-tab="web"]');
 assert(q('#panel-web').classList.contains('is-active')&&!q('#panel-tui').classList.contains('is-active'),'WebChat agent preview tab');
 click('[data-tab="tui"]');
 assert(q('#panel-tui').classList.contains('is-active'),'back to Terminal Vim tab');

 click('#ecoToggle');
 assert(q('#ecoToggle').classList.contains('is-on')&&q('#valFree').textContent==='48%','ECO meter expands free window');

 for(const path of ['docs.html','vim.html','features.html']){
   const link=q('a[href^="'+path+'"]');
   const target=new URL(link?.href||path+'?lang='+lang,location.href);
   assert(target.searchParams.get('lang')===(link&&lang==='zh'?null:lang),'language carried to '+path);
   if(requested==='invalid')target.searchParams.set('lang','invalid');
   localStorage.setItem('hoshi-theme','invalid');
   const frame=document.createElement('iframe');
   frame.style.cssText='position:absolute;left:-10000px;width:'+innerWidth+'px';
   const loaded=new Promise(resolve=>frame.onload=resolve);
   frame.src=target;document.body.append(frame);await loaded;
   const doc=frame.contentDocument;
   assert(doc.documentElement.lang===expectedLang&&doc.querySelector('h1')?.textContent.trim(),'localized '+path);
   assert(doc.querySelector('.language a[aria-current="page"]').search==='?lang='+lang,'current language in '+path);
   checkTheme(doc);
   assert(doc.documentElement.scrollWidth<=innerWidth,path+' overflows at '+innerWidth+'px');
   frame.remove();
 }
 })()`
	files := http.FileServer(http.Dir(root))
	html := strings.Replace(string(index), "</head>", `<script>localStorage.setItem('hoshi-theme','invalid')</script></head>`, 1)
	html = strings.Replace(html, "</body>", browserScript(script)+"</body>", 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, html)
			return
		}
		files.ServeHTTP(w, r)
	})
	for _, lang := range []string{"zh", "en", "ja", "invalid"} {
		t.Run(lang, func(t *testing.T) { runBrowserPage(t, "/?lang="+lang, 320, 640, handler) })
	}
	t.Run("desktop", func(t *testing.T) { runBrowserPage(t, "/?lang=en", 1280, 800, handler) })
}
