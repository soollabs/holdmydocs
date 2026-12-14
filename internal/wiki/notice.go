package wiki

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"unicode"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/parser"
	"github.com/yuin/goldmark/v2/renderer"
	goldmarkhtml "github.com/yuin/goldmark/v2/renderer/html"
	"github.com/yuin/goldmark/v2/text"
	"github.com/yuin/goldmark/v2/util"
)

// noticeKinds are the alert kinds GitHub renders in a blockquote's first line.
var noticeKinds = []string{"NOTE", "TIP", "IMPORTANT", "WARNING", "CAUTION"}

var KindNotice = ast.NewNodeKind("Notice")

// Notice is a GitHub-style alert block: a top-level blockquote whose first
// paragraph opens with a [!KIND] marker, optionally followed by a custom
// title on the same line.
type Notice struct {
	ast.BaseBlock
	Type  string // normalised to upper case, e.g. "WARNING"
	Title string // custom title, empty when the kind name is used
}

func (n *Notice) Kind() ast.NodeKind { return KindNotice }

func (n *Notice) Dump(_ []byte) *ast.NodeDump {
	return ast.NewNodeDump(n, map[string]any{"Type": n.Type, "Title": n.Title})
}

// noticeTransformer turns matching top-level blockquotes into notices.
type noticeTransformer struct{}

func (noticeTransformer) Transform(node *ast.Document, reader text.Reader, _ parser.Context) {
	for child := node.FirstChild(); child != nil; {
		next := child.NextSibling()
		if bq, ok := child.(*ast.Blockquote); ok {
			if notice := parseNotice(bq, reader); notice != nil {
				for c := bq.FirstChild(); c != nil; {
					child := c.NextSibling()
					bq.RemoveChild(c)
					notice.AppendChild(c)
					c = child
				}
				notice.SetPos(bq.Pos())
				notice.SetBlankPreviousLines(bq.HasBlankPreviousLines())
				node.ReplaceChild(bq, notice)
			}
		}
		child = next
	}
}

// parseNotice returns the notice for a blockquote opening with a valid
// [!KIND] marker, or nil when the blockquote stays a plain quote. Goldmark
// splits the marker into several text nodes (the brackets look like a link),
// so the first line is joined back from its text children before matching.
func parseNotice(bq *ast.Blockquote, reader text.Reader) *Notice {
	p, ok := bq.FirstChild().(*ast.Paragraph)
	if !ok {
		return nil
	}
	if _, ok := p.FirstChild().(*ast.Text); !ok {
		return nil
	}
	var line []byte
	var remove []ast.Node
	for c := p.FirstChild(); c != nil; c = c.NextSibling() {
		t, ok := c.(*ast.Text)
		if !ok {
			break
		}
		line = append(line, t.Value.Bytes(reader.Source())...)
		remove = append(remove, c)
		if t.SoftLineBreak() {
			break
		}
	}
	line = util.TrimLeftSpace(line)
	if !bytes.HasPrefix(line, []byte("[!")) {
		return nil
	}
	end := bytes.IndexByte(line[2:], ']')
	if end < 0 {
		return nil
	}
	kind := strings.ToUpper(string(line[2 : 2+end]))
	if !slices.Contains(noticeKinds, kind) {
		return nil
	}
	for _, c := range remove {
		p.RemoveChild(c)
	}
	if p.FirstChild() == nil {
		bq.RemoveChild(p)
	}
	return &Notice{
		Type:  kind,
		Title: strings.TrimSpace(string(util.TrimLeftSpace(line[2+end+1:]))),
	}
}

// renderNotice writes the notice as a tinted panel with a title paragraph.
func renderNotice(w io.Writer, source []byte, n ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
	notice := n.(*Notice)
	if entering {
		title := notice.Title
		if title == "" {
			title = capitalizeFirst(notice.Type)
		}
		_, _ = io.WriteString(w, `<div class="notice notice-`+strings.ToLower(notice.Type)+`"><p class="notice-title">`)
		_, _ = goldmarkhtml.ContextTextWriter(rc).WriteString(title)
		_, _ = io.WriteString(w, "</p>")
	} else {
		_, _ = io.WriteString(w, "</div>")
	}
	return ast.WalkContinue, nil
}

// capitalizeFirst title-cases a notice kind: "WARNING" becomes "Warning".
func capitalizeFirst(s string) string {
	r := []rune(strings.ToLower(s))
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

// noticeParser registers the blockquote-to-notice transform.
type noticeParser struct{}

func (noticeParser) ParserOptions(_ *parser.Config) []parser.Option {
	var t parser.ASTTransformer = noticeTransformer{}
	return []parser.Option{
		parser.WithASTTransformers(util.Prioritized(t, 999)),
	}
}

// noticeHTML renders notice nodes.
type noticeHTML struct{}

func (noticeHTML) RendererOptions(_ *goldmarkhtml.Config) []goldmarkhtml.Option {
	return []goldmarkhtml.Option{
		goldmarkhtml.WithNodeRenderer(KindNotice, goldmarkhtml.NodeRendererFunc(renderNotice)),
	}
}
