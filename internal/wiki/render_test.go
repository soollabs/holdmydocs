package wiki

import (
	"strings"
	"testing"
)

func TestRender(t *testing.T) {
	tests := []struct {
		name            string
		ns              string
		resolve         func(title, ns string) (string, bool)
		input           string
		wantContains    []string
		wantNotContains []string
	}{
		{
			name:         "GFM table",
			resolve:      func(title, ns string) (string, bool) { return "", false },
			input:        "| A | B |\n|---|---|\n| 1 | 2 |",
			wantContains: []string{"<table>"},
		},
		{
			name:         "GFM strikethrough",
			input:        "~~obsolete~~",
			wantContains: []string{"<del>obsolete</del>"},
		},
		{
			name:         "footnote",
			input:        "Note[^1]\n\n[^1]: Detail",
			wantContains: []string{"<sup", "Detail", "footnote"},
		},
		{
			name:            "mermaid block",
			resolve:         func(title, ns string) (string, bool) { return "", false },
			input:           "```mermaid\ngraph TD;\n```",
			wantContains:    []string{"<pre class=\"mermaid\">", "graph TD;"},
			wantNotContains: []string{"language-mermaid"},
		},
		{
			name:            "existing wiki link",
			ns:              "notes",
			resolve:         func(title, ns string) (string, bool) { return "notes/alpha", title == "Alpha" },
			input:           "go to [[Alpha]]",
			wantContains:    []string{"class=\"wiki\"", "href=\"/notes/alpha\"", "<span class=\"br\">[[</span>Alpha<span class=\"br\">]]</span>"},
			wantNotContains: []string{"class=\"missing"},
		},
		{
			name:         "wiki link to a page with URL characters in its name",
			ns:           "notes",
			resolve:      func(title, ns string) (string, bool) { return "notes/what? #1", true },
			input:        "go to [[What]]",
			wantContains: []string{"href=\"/notes/what%3F%20%231\""},
		},
		{
			name:         "missing wiki link",
			ns:           "notes",
			resolve:      func(title, ns string) (string, bool) { return "notes/alpha", title == "Alpha" },
			input:        "go to [[Nowhere]]",
			wantContains: []string{"class=\"missing wiki\"", "href=\"/notes/nowhere\"", "<span class=\"missing-suffix\">+</span>"},
		},
		{
			name:            "wiki link title is escaped",
			resolve:         func(title, ns string) (string, bool) { return "", false },
			input:           `[[<img src=x onerror=alert(1)>]]`,
			wantContains:    []string{"&lt;img src=x onerror=alert(1)&gt;"},
			wantNotContains: []string{"<img src=x onerror=alert(1)>"},
		},
		{
			name:            "mermaid block content stays escaped",
			resolve:         func(title, ns string) (string, bool) { return "", false },
			input:           "```mermaid\n<script>alert(1)</script>\n```",
			wantContains:    []string{"&lt;script&gt;alert(1)&lt;/script&gt;"},
			wantNotContains: []string{"<script>alert(1)</script>"},
		},
		{
			name:            "raw script tag in page body is stripped",
			resolve:         func(title, ns string) (string, bool) { return "", false },
			input:           "hello\n\n<script>alert(document.cookie)</script>\n\nworld",
			wantNotContains: []string{"<script", "alert(document.cookie)"},
		},
		{
			name:            "raw event-handler attribute is stripped",
			resolve:         func(title, ns string) (string, bool) { return "", false },
			input:           `<img src="x" onerror="alert(1)">`,
			wantNotContains: []string{"onerror"},
		},
		{
			name:            "notice",
			input:           "> [!WARNING]\n> Destructive things follow.",
			wantContains:    []string{`<div class="notice notice-warning">`, `<p class="notice-title">Warning</p>`, "Destructive things follow."},
			wantNotContains: []string{"<blockquote"},
		},
		{
			name:            "notice kind is case-insensitive",
			input:           "> [!note]\n> Read this first.",
			wantContains:    []string{`notice-note`, `<p class="notice-title">Note</p>`, "<p>Read this first.</p>"},
			wantNotContains: []string{"<blockquote"},
		},
		{
			name:            "notice with a two-space hard break preserves its body",
			input:           "> [!WARNING]  \n> Back up your files.",
			wantContains:    []string{`<p class="notice-title">Warning</p>`, "<p>Back up your files.</p>"},
			wantNotContains: []string{"<blockquote"},
		},
		{
			name:            "notice with a backslash hard break preserves its body",
			input:           "> [!WARNING]\\\n> Back up your files.",
			wantContains:    []string{`<p class="notice-title">Warning</p>`, "<p>Back up your files.</p>"},
			wantNotContains: []string{"<blockquote"},
		},
		{
			name:            "notice marker followed by text stays a blockquote",
			input:           "> [!NOTE] Before you begin\n> Read this first.",
			wantContains:    []string{"<blockquote", "[!NOTE] Before you begin", "Read this first."},
			wantNotContains: []string{`class="notice`},
		},
		{
			name:            "notice marker followed by inline formatting stays a blockquote",
			input:           "> [!NOTE] Before **you** begin\n> Read this first.",
			wantContains:    []string{"<blockquote", "[!NOTE] Before <strong>you</strong> begin", "Read this first."},
			wantNotContains: []string{`class="notice`},
		},
		{
			name:            "unknown notice kind stays a blockquote",
			input:           "> [!BOGUS]\n> Still a quote.",
			wantContains:    []string{"<blockquote", "[!BOGUS]"},
			wantNotContains: []string{`class="notice`},
		},
		{
			name:            "nested notice marker stays a blockquote",
			input:           "- item\n\n  > [!NOTE]\n  > Nested stays.",
			wantContains:    []string{"<blockquote"},
			wantNotContains: []string{`class="notice`},
		},
		{
			name:         "notice survives the sanitizer with its classes",
			input:        "> [!CAUTION]\n> **Careful.**",
			wantContains: []string{`<div class="notice notice-caution">`, `<strong>Careful.</strong>`},
		},
		{
			name:         "image alt survives the sanitizer",
			resolve:      func(title, ns string) (string, bool) { return "", false },
			input:        `![alt with + ? & and an em dash —](/_/attachments/x.png)`,
			wantContains: []string{`alt="alt with + ? &amp; and an em dash —"`, `src="/_/attachments/x.png"`},
		},
		{
			name:            "raw img alt with special characters is kept",
			resolve:         func(title, ns string) (string, bool) { return "", false },
			input:           `<img src="/x.png" alt="screenshot + ? — (step 1)">`,
			wantContains:    []string{`alt="screenshot + ? — (step 1)"`},
			wantNotContains: []string{`<img src="/x.png">`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := NewRenderer(tt.resolve)
			output, err := r.Render(tt.input, tt.ns)
			if err != nil {
				t.Fatalf("Render failed: %v", err)
			}

			html := string(output)
			for _, want := range tt.wantContains {
				if !strings.Contains(html, want) {
					t.Errorf("Output should contain %q, but got:\n%s", want, html)
				}
			}
			for _, notWant := range tt.wantNotContains {
				if strings.Contains(html, notWant) {
					t.Errorf("Output should NOT contain %q, but got:\n%s", notWant, html)
				}
			}
		})
	}
}

func TestRenderWrapsTables(t *testing.T) {
	r := NewRenderer(func(title, ns string) (string, bool) { return "", false })
	got, err := r.Render("| A | B |\n|---|---|\n| 1 | 2 |\n\n`<table>` stays text", "")
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	if n := strings.Count(s, `<div class="ui-table-wrap"><table>`); n != 1 {
		t.Errorf("want one wrapped table, got %d: %s", n, s)
	}
	if n := strings.Count(s, "</table></div>"); n != 1 {
		t.Errorf("want one closed wrapper, got %d: %s", n, s)
	}
	if !strings.Contains(s, "&lt;table&gt;") {
		t.Errorf("literal table text should stay escaped: %s", s)
	}
	plain, err := r.Render("no tables here", "")
	if err != nil || strings.Contains(string(plain), "ui-table-wrap") {
		t.Errorf("page without a table gained a wrapper: %q %v", plain, err)
	}
}
