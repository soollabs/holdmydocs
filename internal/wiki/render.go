package wiki

import (
	"bytes"
	"fmt"
	"html"
	htmltemplate "html/template"
	"regexp"
	"strings"

	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark/v2/extension"
	"github.com/yuin/goldmark/v2/parser"
	goldmarkhtml "github.com/yuin/goldmark/v2/renderer/html"
)

var sanitizePolicy = newSanitizePolicy()

func newSanitizePolicy() *bluemonday.Policy {
	p := bluemonday.UGCPolicy()
	p.AllowAttrs("class").OnElements("a", "span", "pre", "code", "div", "li", "p")
	p.AllowAttrs("role").OnElements("a", "div", "sup")
	p.AllowElements("input")
	p.AllowAttrs("type", "checked", "disabled").OnElements("input")
	// Allow plain-text alt text without UGC's restrictive character matching.
	p.AllowAttrs("alt").OnElements("img")
	return p
}

type Renderer struct {
	parser  parser.Parser
	html    goldmarkhtml.Renderer
	resolve func(title, ns string) (slug string, ok bool)
}

// NewRenderer creates a renderer with a namespace-aware wiki-link resolver.
func NewRenderer(resolve func(title, ns string) (slug string, ok bool)) *Renderer {
	return &Renderer{
		parser: parser.New(parser.WithExtensions(
			extension.NewGFMParser(),
			extension.NewFootnoteParser(),
			noticeParser{},
		)),
		html: goldmarkhtml.New(
			goldmarkhtml.WithUnsafe(),
			goldmarkhtml.WithExtensions(
				extension.NewGFMHTMLRenderer(),
				extension.NewFootnoteHTMLRenderer(),
				noticeHTML{},
			),
		),
		resolve: resolve,
	}
}

func (r *Renderer) convert(body string) (string, error) {
	source := []byte(body)
	doc := r.parser.Parse(source)
	var buf bytes.Buffer
	if err := r.html.Render(&buf, source, doc); err != nil {
		return "", fmt.Errorf("rendering markdown: %w", err)
	}
	return wrapTables(sanitizePolicy.Sanitize(r.processMermaidBlocks(buf.String()))), nil
}

// wrapTables puts every table in a scrolling wrapper, so a wide table scrolls
// inside the page column instead of squeezing its columns or overflowing it.
// It runs on sanitised output: text containing "<table" is already escaped,
// and every table element is well formed.
func wrapTables(h string) string {
	if !strings.Contains(h, "<table") {
		return h
	}
	h = strings.ReplaceAll(h, "<table", `<div class="ui-table-wrap"><table`)
	return strings.ReplaceAll(h, "</table>", "</table></div>")
}

// Render renders body for an authenticated viewer using the page's namespace for link resolution.
func (r *Renderer) Render(body, ns string) (htmltemplate.HTML, error) {
	return r.RenderFiltered(body, ns, nil)
}

// RenderFiltered renders body for an authenticated viewer, treating wiki-links
// whose resolved slug fails allow as missing so callers cannot probe forbidden
// namespaces. A nil allow permits every resolved target.
func (r *Renderer) RenderFiltered(body, ns string, allow func(slug string) bool) (htmltemplate.HTML, error) {
	body = r.processWikiLinks(body, ns, allow)
	htmlStr, err := r.convert(body)
	if err != nil {
		return "", err
	}
	return htmltemplate.HTML(htmlStr), nil
}

func (r *Renderer) processWikiLinks(body, ns string, allow func(slug string) bool) string {
	return WikiLinkOrCodeRE.ReplaceAllStringFunc(body, func(match string) string {
		if !strings.HasPrefix(match, "[[") {
			return match
		}
		title := match[2 : len(match)-2]
		escaped := html.EscapeString(title)

		if slug, ok := r.resolve(title, ns); ok && (allow == nil || allow(slug)) {
			return fmt.Sprintf(`<a class="wiki" href="%s"><span class="br">[[</span>%s<span class="br">]]</span></a>`, PageURL(slug), escaped)
		}
		// Guess a namespace-local slug so the link can create the page in the correct namespace.
		if ns == "" {
			return fmt.Sprintf(`<span class="missing wiki"><span class="br">[[</span>%s<span class="br">]]</span></span>`, escaped)
		}
		slug := NamespaceSlug(ns, Slugify(title))
		return fmt.Sprintf(`<a class="missing wiki" href="%s"><span class="br">[[</span>%s<span class="br">]]</span><span class="missing-suffix">+</span></a>`, PageURL(slug), escaped)
	})
}

// RenderPublic renders a page body for an anonymous viewer, hiding private and nonexistent link targets.
func (r *Renderer) RenderPublic(body, ns string, isPublicLink func(slug string) bool) (htmltemplate.HTML, error) {
	body = WikiLinkOrCodeRE.ReplaceAllStringFunc(body, func(match string) string {
		if !strings.HasPrefix(match, "[[") {
			return match
		}
		title := match[2 : len(match)-2]
		escaped := html.EscapeString(title)
		slug, ok := r.resolve(title, ns)
		if ok && isPublicLink(slug) {
			return fmt.Sprintf(`<a class="wiki" href="%s">%s</a>`, PageURL(slug), escaped)
		}
		return escaped
	})

	htmlStr, err := r.convert(body)
	if err != nil {
		return "", err
	}
	return htmltemplate.HTML(htmlStr), nil
}

// RenderStatic renders body for a namespace export, hiding links to pages outside the export.
func (r *Renderer) RenderStatic(body, ns string, hrefFor func(slug string) (href string, ok bool)) (htmltemplate.HTML, error) {
	body = WikiLinkOrCodeRE.ReplaceAllStringFunc(body, func(match string) string {
		if !strings.HasPrefix(match, "[[") {
			return match
		}
		title := match[2 : len(match)-2]
		escaped := html.EscapeString(title)
		slug, ok := r.resolve(title, ns)
		if !ok {
			return escaped
		}
		href, ok := hrefFor(slug)
		if !ok {
			return escaped
		}
		return fmt.Sprintf(`<a class="wiki" href="%s">%s</a>`, href, escaped)
	})

	htmlStr, err := r.convert(body)
	if err != nil {
		return "", err
	}
	return htmltemplate.HTML(htmlStr), nil
}

func (r *Renderer) processMermaidBlocks(htmlStr string) string {
	re := regexp.MustCompile(`<pre>\s*<code class="language-mermaid">([\s\S]*?)</code>\s*</pre>`)
	return re.ReplaceAllStringFunc(htmlStr, func(match string) string {
		matches := re.FindStringSubmatch(match)
		if len(matches) > 1 {
			// Preserve escaped content; mermaid.js reads the browser-decoded textContent.
			content := matches[1]
			return fmt.Sprintf(`<pre class="mermaid">%s</pre>`, content)
		}
		return match
	})
}
