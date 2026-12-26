package webchat

import (
	"io"
	"net/http"
	"testing"
)

func TestStreamingSelectionBrowser(t *testing.T) {
	script := `(async()=>{
 const assert=(ok,label)=>{if(!ok)throw Error(label)};
 await browserWait(()=>document.querySelector('#message')&&generationTasks instanceof Map,'WebChat loaded');
 if(document.body.classList.contains('collapsed')) $('railExpand').click();
 await browserWait(()=>$('list').querySelector('.item-text')?.getBoundingClientRect().width>0,'sidebar title visible after expansion');
 const rowText=$('list').querySelector('.item-text');
 assert(getComputedStyle(rowText).userSelect==='text','sidebar session title is selectable');
 const selection=getSelection(),sideRange=document.createRange();sideRange.setStart(rowText.firstChild,0);sideRange.setEnd(rowText.firstChild,10);
 selection.removeAllRanges();selection.addRange(sideRange);
 assert(selection.toString()==='Selectable','sidebar title selection remains precise');
 selection.removeAllRanges();document.dispatchEvent(new Event('selectionchange'));
 const article=node('article','msg'),reply=node('div','assistant'),p=node('p','', 'Keep this selected text stable');
 reply.append(p);article.append(reply);messageList.append(article);
 const task={article,reply};generationTasks.set('selection-fixture',task);
 const range=document.createRange();range.setStart(p.firstChild,0);range.setEnd(p.firstChild,11);
 selection.removeAllRanges();selection.addRange(range);
 p.dispatchEvent(new Event('selectstart',{bubbles:true}));
 updateStreamingHTML(reply,'<p>Keep this selected text stable while more tokens arrive</p>');
 assert(selection.toString()==='Keep this s'&&reply.textContent==='Keep this selected text stable','live answer selection stays intact');
 let deferredAction=false;
 assert(deferUntilSelectionClear(article,()=>{deferredAction=true}),'transcript replacement is deferred while selected');
 releaseStreamSelectionLocks();
 selection.removeAllRanges();document.dispatchEvent(new Event('selectionchange'));
 assert(reply.textContent==='Keep this selected text stable while more tokens arrive','latest stream content flushes after selection');
 assert(deferredAction,'deferred transcript redraw runs after selection');
 const card=createThinkingCard({html:'<p>Reasoning text selected here</p>',streaming:true,open:true});article.prepend(card.el);
 task.thinkingBody=card.el.querySelector('.thinking-body');
 const thought=task.thinkingBody.querySelector('p');
 const thoughtRange=document.createRange();thoughtRange.setStart(thought.firstChild,0);thoughtRange.setEnd(thought.firstChild,9);
 selection.addRange(thoughtRange);thought.dispatchEvent(new Event('selectstart',{bubbles:true}));
 card.update('<p>Reasoning text selected here and extended</p>','Reasoning text selected here and extended',500);
 card.finish(500);
 assert(selection.toString()==='Reasoning'&&thought.textContent==='Reasoning text selected here'&&!task.thinkingBody.hidden,'thinking selection stays visible while stream ends');
 releaseStreamSelectionLocks();
 selection.removeAllRanges();document.dispatchEvent(new Event('selectionchange'));
 assert(task.thinkingBody.textContent==='Reasoning text selected here and extended'&&task.thinkingBody.hidden,'thinking content flushes and closes after selection');
 const codeArticle=node('article','msg'),codeReply=node('div','assistant');
 codeReply.innerHTML='<pre><code class="language-go">fmt.Println("old")</code></pre>';
 codeArticle.append(codeReply);messageList.append(codeArticle);
 generationTasks.set('code-selection-fixture',{article:codeArticle,reply:codeReply});
 const codeText=codeReply.querySelector('code').firstChild,codeRange=document.createRange();
 codeRange.setStart(codeText,0);codeRange.setEnd(codeText,11);selection.addRange(codeRange);
 codeReply.querySelector('pre').dispatchEvent(new Event('selectstart',{bubbles:true}));
 scheduleStreamDomPaint(()=>updateStreamingAssistant(codeReply,'<pre><code class="language-go">fmt.Println("new")</code></pre>','~~~go\nfmt.Println("new")'));
 finishStreamingAssistant(codeReply);
 assert(selection.toString()==='fmt.Println'&&!codeReply.querySelector('.code-block'),'code copy frame waits until current selection ends');
 releaseStreamSelectionLocks();selection.removeAllRanges();document.dispatchEvent(new Event('selectionchange'));
 assert(codeReply.querySelector('.code-block .copy-code')&&codeReply.textContent.includes('new'),'streaming code gets the final copy frame');
 generationTasks.delete('code-selection-fixture');codeArticle.remove();
 const mathReply=node('div','assistant');
 updateStreamingAssistant(mathReply,'<p>Math stays <span>$x^2$</span></p>','Math stays $x^2$');
 assert(!mathReply.querySelector('.math-inline'),'default streaming defers math decoration');
 finishStreamingAssistant(mathReply);
 assert(mathReply.querySelector('.math-inline'),'complete inline math renders at segment end');
 const liveMath=node('div','assistant');
 updateStreamingAssistant(liveMath,'<p>Math stays <span>$x^2$</span></p>','Math stays $x^2$',true);
 assert(liveMath.querySelector('.math-inline'),'opt-in inline math renders during the stream');
 generationTasks.delete('selection-fixture');article.remove();
 })()`
	handler := webChatBrowserPage(script, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/settings":
			_, _ = io.WriteString(w, `{"language":"en"}`)
		case "/api/sessions":
			_, _ = io.WriteString(w, `[{"id":"side-fixture","name":"Selectable session title"}]`)
		case "/api/models":
			_, _ = io.WriteString(w, `{"installed":[],"current":""}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	runBrowserPage(t, "/page", 1000, 760, handler)
}
