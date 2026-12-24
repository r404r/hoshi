package webchat

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestComposerBrowser(t *testing.T) {
	script := `(async()=>{
 await browserWait(()=>conversations.some(s=>s.id==='local'));
 await openSession('local');
 const t=document.querySelector('#message'), b=document.querySelector('#composerExpand');
 const expected=new URLSearchParams(location.search);
 if(innerWidth!==Number(expected.get('width'))||innerHeight!==Number(expected.get('height')))throw Error('viewport '+innerWidth+'x'+innerHeight);
 t.value=Array(80).fill('long draft').join('\n');t.dispatchEvent(new Event('input'));t.focus();t.setSelectionRange(2,12);
 if(t.scrollHeight<=t.clientHeight || getComputedStyle(t).scrollbarColor.startsWith('rgba(0, 0, 0, 0)'))throw Error('scrollbar');
 b.click();if(b.getAttribute('aria-expanded')!=='true'||document.activeElement!==t||t.selectionStart!==2||t.selectionEnd!==12)throw Error('expand selection');
 t.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',isComposing:true,bubbles:true,cancelable:true}));
 if(b.getAttribute('aria-expanded')!=='true')throw Error('composition escape collapsed editor');
 const dt=new DataTransfer();for(let i=0;i<30;i++)dt.items.add(new File(['x'],'draft-'+i+'.txt',{type:'text/plain'}));document.querySelector('#upload').files=dt.files;document.querySelector('#upload').dispatchEvent(new Event('change'));await fileQueue;
 t.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true,cancelable:true}));
 const files=document.querySelector('#files'),actions=document.querySelector('.actions'),attach=document.querySelector('#attach');
 if(b.getAttribute('aria-expanded')!=='false'||!files.textContent.includes('draft-0.txt')||t.value.split('\n').length!==80)throw Error('collapse draft');
 const fr=files.getBoundingClientRect(),br=b.getBoundingClientRect(),ar=actions.getBoundingClientRect(),tr=t.getBoundingClientRect(),atr=attach.getBoundingClientRect();
 if(br.top<fr.bottom)throw Error('expand button overlaps attachments');
 if(atr.top<tr.bottom-1)throw Error('attach button overlaps textarea');
 if(getComputedStyle(document.querySelector('#workspacePath')).direction!=='ltr'||getComputedStyle(document.querySelector('#workspacePath')).textAlign!=='center')throw Error('workspace path must stay ltr and centered');
 if(innerWidth<=700&&(files.scrollHeight<=files.clientHeight||ar.top<0||ar.bottom>innerHeight))throw Error('mobile attachment layout');
 const remove=files.querySelector('.chip-remove'),rr=remove.getBoundingClientRect();
 if(document.elementFromPoint(rr.left+rr.width/2,rr.top+rr.height/2)!==remove)throw Error('attachment button covered');
 remove.click();if(files.textContent.includes('draft-0.txt'))throw Error('remove attachment');
 if(innerWidth<=700){files.scrollTop=files.scrollHeight;if(files.scrollTop<=0)throw Error('attachment scroll')}
 current='test';openSession=async()=>{};window.fetch=async()=>new Response('event: stopped-before-token\ndata: {}\n\n');
 t.value='  '+t.value+'  ';t.dispatchEvent(new Event('input'));const draft=t.value;
 await document.querySelector('#composer').onsubmit({preventDefault(){}});
 if(t.value!==draft||!files.textContent.includes('draft-1.txt')||t.scrollHeight<=t.clientHeight)throw Error('cancel restore');
 })()`
	for _, size := range []struct{ width, height int }{{1280, 800}, {390, 844}} {
		t.Run(fmt.Sprintf("%dx%d", size.width, size.height), func(t *testing.T) {
			runBrowserPage(t, "/page", size.width, size.height, webChatBrowserPage(script, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/sessions":
					_, _ = io.WriteString(w, `[{"id":"local"}]`)
				case "/api/sessions/local":
					_, _ = io.WriteString(w, `{"id":"local"}`)
				default:
					_, _ = io.WriteString(w, `{}`)
				}
			})))
		})
	}
}

func browserScript(script string) string {
	return `<script>
 async function browserWait(check, label='condition') {
   const deadline=Date.now()+22000;
   while(!check()){
     if(Date.now()>deadline)throw Error('Timed out: '+label);
     await new Promise(resolve=>setTimeout(resolve,25));
   }
 }
 window.addEventListener('load',async()=>{
   try{await ` + script + `;parent.browserResult('passed')}
   catch(e){parent.browserResult(e.stack||String(e))}
 });
 </script>`
}

func webChatBrowserPage(script string, api http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/page" {
			api.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, strings.Replace(page, "</body>", browserScript(script)+"</body>", 1))
	})
}

func findChrome() (string, error) {
	for _, candidate := range []string{
		"google-chrome",
		"chromium",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
	} {
		if path, err := exec.LookPath(candidate); err == nil {
			return path, nil
		}
	}
	return "", exec.ErrNotFound
}

func runBrowserPage(t *testing.T, pageURL string, width, height int, handler http.Handler) {
	t.Helper()
	chrome, err := findChrome()
	if err != nil {
		t.Skip("Chrome unavailable")
	}
	separator := "?"
	if strings.Contains(pageURL, "?") {
		separator = "&amp;"
	}
	result := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/browser-test":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprintf(w, `<script>function browserResult(result){fetch('/browser-result',{method:'POST',body:result})}</script><iframe style="border:0;width:%dpx;height:%dpx" src="%s%swidth=%d&amp;height=%d"></iframe>`, width, height, pageURL, separator, width, height)
		case "/browser-result":
			body, _ := io.ReadAll(r.Body)
			select {
			case result <- string(body):
			default:
			}
		default:
			handler.ServeHTTP(w, r)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, chrome, "--headless", "--no-sandbox", "--disable-gpu", "--disable-dev-shm-usage", "--user-data-dir="+filepath.Join(t.TempDir(), "profile"), "--window-size=1400,1000", server.URL+"/browser-test")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { finished <- cmd.Wait() }()
	select {
	case message := <-result:
		cancel()
		<-finished
		if message != "passed" {
			t.Fatal(message)
		}
	case err := <-finished:
		t.Fatalf("Chrome exited before reporting a result: %v\n%s", err, stderr.String())
	}
}
