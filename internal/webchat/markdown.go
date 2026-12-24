package webchat

import (
	"bytes"
	stdhtml "html"
	"regexp"
	"strings"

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
		language, code := matches[1], stdhtml.UnescapeString(matches[2])
		lexer := lexers.Get(language)
		if lexer == nil {
			lexer = lexers.Analyse(code)
		}
		if lexer == nil {
			return block
		}
		tokens, err := lexer.Tokenise(nil, code)
		if err != nil {
			return block
		}
		var highlighted strings.Builder
		if err := codeHTMLFormatter.Format(&highlighted, styles.Get("monokai"), tokens); err != nil {
			return block
		}
		class := ""
		if language != "" {
			class = ` class="language-` + language + `"`
		}
		return `<pre><code` + class + `>` + highlighted.String() + `</code></pre>`
	})
}
