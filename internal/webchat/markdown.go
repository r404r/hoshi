package webchat

import (
	"bytes"
	"crypto/sha256"
	stdhtml "html"
	"regexp"
	"strings"
	"sync"

	chromahtml "github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer/html"
)

var markdown = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithRendererOptions(html.WithHardWraps()),
)

var markdownCodeBlock = regexp.MustCompile(`(?s)<pre><code(?: class="language-([\w+.-]+)")?>(.*?)</code></pre>`)
var markdownExternalLink = regexp.MustCompile(`<a href="(https?://[^"]+)">`)
var markdownTable = regexp.MustCompile(`(?s)<table>(.*?)</table>`)
var codeHTMLFormatter = chromahtml.New(chromahtml.WithClasses(false), chromahtml.PreventSurroundingPre(true))
var codeHighlightStyle = styles.Get("monokai")

const codeHighlightCacheMax = 256

var (
	codeHighlightMu    sync.RWMutex
	codeHighlightCache = make(map[[32]byte]string, 64)
)

func renderMarkdown(source string) string {
	var rendered bytes.Buffer
	if err := markdown.Convert([]byte(source), &rendered); err != nil {
		return "<p>Unable to render this response.</p>"
	}
	out := highlightMarkdownCodeBlocks(rendered.String())
	out = markdownExternalLink.ReplaceAllString(out, `<a href="$1" target="_blank" rel="noopener noreferrer">`)
	out = markdownTable.ReplaceAllString(out, `<div class="table-wrap"><table>$1</table></div>`)
	return out
}

func highlightMarkdownCodeBlocks(rendered string) string {
	return markdownCodeBlock.ReplaceAllStringFunc(rendered, func(block string) string {
		matches := markdownCodeBlock.FindStringSubmatch(block)
		if len(matches) != 3 {
			return block
		}
		language := matches[1]
		if language == "" {
			// Skip expensive 200+ lexer heuristic analysis on unlabeled fences.
			return block
		}
		code := stdhtml.UnescapeString(matches[2])
		cacheKey := sha256.Sum256([]byte(language + "\x00" + code))

		codeHighlightMu.RLock()
		if cached, ok := codeHighlightCache[cacheKey]; ok {
			codeHighlightMu.RUnlock()
			return cached
		}
		codeHighlightMu.RUnlock()

		lexer := lexers.Get(language)
		if lexer == nil {
			return block
		}
		tokens, err := lexer.Tokenise(nil, code)
		if err != nil {
			return block
		}
		var highlighted strings.Builder
		if err := codeHTMLFormatter.Format(&highlighted, codeHighlightStyle, tokens); err != nil {
			return block
		}
		result := `<pre><code class="language-` + language + `">` + highlighted.String() + `</code></pre>`

		codeHighlightMu.Lock()
		if len(codeHighlightCache) >= codeHighlightCacheMax {
			clear(codeHighlightCache)
		}
		codeHighlightCache[cacheKey] = result
		codeHighlightMu.Unlock()

		return result
	})
}
