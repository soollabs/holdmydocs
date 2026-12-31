package web

import (
	"hmd/internal/testhttp"

	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"hmd/internal/wiki"
)

func seedNewPageTemplate(t *testing.T, app *testApp, slugTemplate, titleTemplate, bodyTemplate string) {
	t.Helper()
	yaml := "new:\n  template: entry\n  slug: '" + slugTemplate + "'\n"
	if err := writeNamespaceConfig(t, app, testNS, yaml); err != nil {
		t.Fatalf("writing namespace config: %v", err)
	}
	authorName, authorEmail := app.gitAuthor("admin")
	tpl := wiki.Page{Slug: testNS + "/entry", Title: titleTemplate, Body: bodyTemplate}
	if _, err := app.Store.Save(wiki.HiddenFile(testNS+"/entry"), tpl.Encode(), "seed template", authorName, authorEmail); err != nil {
		t.Fatalf("seeding template page: %v", err)
	}
}

var (
	draftSlugRe  = regexp.MustCompile(`id="cm-host" data-slug="([^"]*)"`)
	draftTitleRe = regexp.MustCompile(`id="title"[^>]*value="([^"]*)"`)
	draftTagsRe  = regexp.MustCompile(`id="tags"[^>]*value="([^"]*)"`)
	draftBodyRe  = regexp.MustCompile(`(?s)id="editor-src"[^>]*>(.*?)</textarea>`)
)

func draftField(re *regexp.Regexp, body string) string {
	m := re.FindStringSubmatch(body)
	if m == nil {
		return ""
	}
	return html.UnescapeString(m[1])
}

func TestTopbarNewStartsBlankAfterSave(t *testing.T) {
	app, server, client := newTestAppFull(t)
	defer server.Close()

	_, index := fetch(t, client, http.MethodGet, server.URL+"/"+testNS+"/")
	links := linksIn(t, index, `id="new-page"`, "</a>")
	if len(links) != 1 {
		t.Fatalf("New links = %v", links)
	}
	// Reuse the original link, as a second tab or a cached index would.
	open := func() string {
		t.Helper()
		status, edit := fetch(t, client, http.MethodGet, server.URL+html.UnescapeString(links[0]))
		slug := draftField(draftSlugRe, edit)
		if status != http.StatusOK || !strings.HasPrefix(slug, testNS+"/") {
			t.Fatalf("New returned %d with slug %q", status, slug)
		}
		if draftField(draftBodyRe, edit) != "" || !strings.Contains(edit, `name="basehash" value=""`) {
			t.Fatalf("New loaded an existing revision of %q", slug)
		}
		return slug
	}
	save := func(slug, body string) {
		t.Helper()
		resp, err := postPageSave(t, client, server, slug, url.Values{"title": {"Field notes"}, "body": {body}})
		if err != nil {
			t.Fatal(err)
		}
		if err := resp.Body.Close(); err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("save %q returned %d, close error %v", slug, resp.StatusCode, err)
		}
	}
	first := open()
	save(first, "First observation.")

	// Simulate a sync that reached the working tree before the next index refresh.
	synced := wiki.Page{Slug: first + "-2", Title: "Synced", Body: "Keep this note."}
	if _, err := app.Store.Save(wiki.PageFile(synced.Slug), synced.Encode(), "sync", "t", "t@e"); err != nil {
		t.Fatal(err)
	}
	second := open()
	if second == first || second == synced.Slug {
		t.Fatalf("New reused occupied path %q", second)
	}
	save(second, "Second observation.")
	for slug, want := range map[string]string{first: "First observation.", synced.Slug: synced.Body, second: "Second observation."} {
		_, edit := fetch(t, client, http.MethodGet, server.URL+"/"+slug+"?do=edit")
		if got := strings.TrimSpace(draftField(draftBodyRe, edit)); got != want {
			t.Errorf("Edit %q body = %q, want %q", slug, got, want)
		}
	}
}

func TestNewPageSlugRendersFromNow(t *testing.T) {
	app, server, client := newTestAppFull(t)
	defer server.Close()

	seedNewPageTemplate(t, app, `{{.Now.Format "2006-01-02"}}`, `{{.Now.Format "2006-01-02"}}`, "Template content.")

	resp, err := testhttp.Get(t, client, server.URL+"/_/new?ns="+testNS)
	if err != nil {
		t.Fatalf("POST /_/new: %v", err)
	}
	{
		response := resp
		defer func() {
			if err := response.Body.Close(); err != nil {
				t.Errorf("closing response body: %v", err)
			}
		}()
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (draft rendered inline, no redirect)", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)

	today := time.Now().Format("2006-01-02")
	if slug := draftField(draftSlugRe, string(body)); slug != testNS+"/"+today {
		t.Errorf("slug = %q, want %q", slug, testNS+"/"+today)
	}
	if !strings.Contains(string(body), "Template content.") {
		t.Errorf("draft edit form missing template content: %s", body)
	}

	if _, _, err := app.Store.Read(wiki.PageFile(testNS + "/" + today)); err == nil {
		t.Error("page should not be created until Save, but it was persisted by /_/new")
	}
}

func TestNewPageNeverOverwritesExisting(t *testing.T) {
	app, server, client := newTestAppFull(t)
	defer server.Close()

	seedNewPageTemplate(t, app, `{{.Now.Format "2006-01-02"}}`, "Title", "Fresh from template.")

	today := time.Now().Format("2006-01-02")
	authorName, authorEmail := app.gitAuthor("admin")
	existing := wiki.Page{Slug: testNS + "/" + today, Title: "Already here", Body: "Don't touch me."}
	if _, err := app.Store.Save(wiki.PageFile(existing.Slug), existing.Encode(), "seed existing", authorName, authorEmail); err != nil {
		t.Fatalf("seeding existing page: %v", err)
	}
	if err := app.Index.Update(existing); err != nil {
		t.Fatalf("indexing: %v", err)
	}

	noRedirectClient := &http.Client{
		Jar:           client.Jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := testhttp.Get(t, noRedirectClient, server.URL+"/_/new?ns="+testNS)
	if err != nil {
		t.Fatalf("POST /_/new: %v", err)
	}
	{
		response := resp
		defer func() {
			if err := response.Body.Close(); err != nil {
				t.Errorf("closing response body: %v", err)
			}
		}()
	}
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", resp.StatusCode)
	}
	if want := "/" + testNS + "/" + today + "?do=edit"; resp.Header.Get("Location") != want {
		t.Errorf("Location = %q, want %q", resp.Header.Get("Location"), want)
	}

	viewResp, err := testhttp.Get(t, client, server.URL+"/"+testNS+"/"+today)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	{
		response := viewResp
		defer func() {
			if err := response.Body.Close(); err != nil {
				t.Errorf("closing response body: %v", err)
			}
		}()
	}
	body, _ := io.ReadAll(viewResp.Body)
	if !strings.Contains(string(body), "Don&#39;t touch me.") && !strings.Contains(string(body), "Don't touch me.") {
		t.Errorf("existing page content was overwritten: %s", body)
	}
	if strings.Contains(string(body), "Fresh from template.") {
		t.Error("existing page should not be overwritten by the template")
	}
}

func TestNewPageRejectsUnsafeRenderedSlugs(t *testing.T) {
	tests := []struct {
		name, slugTemplate string
	}{
		{"contains slash", "sub/dir"},
		{"dot-dot", "../escape"},
		{"leading dot", ".hidden"},
		{"empty", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, server, client := newTestAppFull(t)
			defer server.Close()
			seedNewPageTemplate(t, app, tt.slugTemplate, "Title", "Body.")

			resp, err := testhttp.Get(t, client, server.URL+"/_/new?ns="+testNS)
			if err != nil {
				t.Fatalf("POST /_/new: %v", err)
			}
			{
				response := resp
				defer func() {
					if err := response.Body.Close(); err != nil {
						t.Errorf("closing response body: %v", err)
					}
				}()
			}
			if resp.StatusCode != http.StatusBadRequest {
				t.Errorf("status = %d, want 400 for slug template %q", resp.StatusCode, tt.slugTemplate)
			}
		})
	}
}

func TestNewPageRejectsUnsafeTemplatePage(t *testing.T) {
	app, server, client := newTestAppFull(t)
	defer server.Close()
	seedNewPageTemplate(t, app, "page", "Title", "Body.")
	app.Namespaces()[testNS].New.Template = "../private"

	resp, err := testhttp.Get(t, client, server.URL+"/_/new?ns="+testNS)
	if err != nil {
		t.Fatalf("POST /_/new: %v", err)
	}
	{
		response := resp
		defer func() {
			if err := response.Body.Close(); err != nil {
				t.Errorf("closing response body: %v", err)
			}
		}()
	}
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
}

func TestNewPageTemplateStaysHiddenFromListingsAndSearch(t *testing.T) {
	app, server, client := newTestAppFull(t)
	defer server.Close()

	seedNewPageTemplate(t, app, `{{.Now.Format "2006-01-02"}}`, "Title", "Body.")

	if app.Index.Exists(testNS + "/entry") {
		t.Error("template page should not be in the search index")
	}

	resp, err := testhttp.Get(t, client, server.URL+"/_/new?ns="+testNS)
	if err != nil {
		t.Fatalf("POST /_/new: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	if err := resp.Body.Close(); err != nil {
		t.Errorf("closing response body: %v", err)
	}

	today := time.Now().Format("2006-01-02")
	if app.Index.Exists(testNS + "/" + today) {
		t.Error("draft entry should not be indexed until it is saved")
	}

	saveResp, err := postPageSave(t, client, server, testNS+"/"+today, url.Values{
		"title": {draftField(draftTitleRe, string(body))}, "body": {"Body."}, "basehash": {""},
	})
	if err != nil {
		t.Fatalf("POST save: %v", err)
	}
	if err := saveResp.Body.Close(); err != nil {
		t.Errorf("closing response body: %v", err)
	}

	if !app.Index.Exists(testNS + "/" + today) {
		t.Error("entry should be indexed once actually saved")
	}
	if app.Index.Exists(testNS + "/entry") {
		t.Error("template page should still not be in the search index after use")
	}
}

func TestNewPageUnknownNamespace404s(t *testing.T) {
	_, server, client := newTestAppFull(t)
	defer server.Close()

	resp, err := testhttp.Get(t, client, server.URL+"/_/new?ns=nope")
	if err != nil {
		t.Fatalf("POST /_/new: %v", err)
	}
	{
		response := resp
		defer func() {
			if err := response.Body.Close(); err != nil {
				t.Errorf("closing response body: %v", err)
			}
		}()
	}
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404 for a namespace with no new: template", resp.StatusCode)
	}
}

// TestNewPageMissingTemplateFallsBack tests creation without a template page.
func TestNewPageMissingTemplateFallsBack(t *testing.T) {
	app, server, client := newTestAppFull(t)
	defer server.Close()

	if err := writeNamespaceConfig(t, app, testNS, "new:\n  template: entry\n  slug: '{{.Now.Format \"2006-01-02\"}}'\n"); err != nil {
		t.Fatalf("writing namespace config: %v", err)
	}

	resp, err := testhttp.Get(t, client, server.URL+"/_/new?ns="+testNS)
	if err != nil {
		t.Fatalf("POST /_/new: %v", err)
	}
	{
		response := resp
		defer func() {
			if err := response.Body.Close(); err != nil {
				t.Errorf("closing response body: %v", err)
			}
		}()
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (draft rendered inline, no redirect)", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)

	slug := testNS + "/" + time.Now().Format("2006-01-02")
	if got := draftField(draftSlugRe, string(body)); got != slug {
		t.Errorf("slug = %q, want %q", got, slug)
	}
	if got := draftField(draftTitleRe, string(body)); got != time.Now().Format("2006-01-02") {
		t.Errorf("title = %q, want the slug it was named after", got)
	}
}

// TestNewPageSubstitutesTitleTagsAndBody tests template substitution for page fields.
func TestNewPageSubstitutesTitleTagsAndBody(t *testing.T) {
	app, server, client := newTestAppFull(t)
	defer server.Close()

	seedNewPageTemplate(t, app, `{{.Now.Format "2006-01-02"}}`,
		`{{.Now.Format "Monday, 2 January 2006"}}`,
		`Written by {{.User}} in {{.Namespace}} at {{.Now.Format "15:04"}}.`)

	tpl := wiki.Page{
		Slug:  testNS + "/entry",
		Title: `{{.Now.Format "Monday, 2 January 2006"}}`,
		Tags:  []string{`{{.Now.Format "2006-01"}}`, "notes"},
		Body:  `Written by {{.User}} in {{.Namespace}} at {{.Now.Format "15:04"}}.`,
	}
	authorName, authorEmail := app.gitAuthor("admin")
	if _, err := app.Store.Save(wiki.HiddenFile(testNS+"/entry"), tpl.Encode(), "seed template", authorName, authorEmail); err != nil {
		t.Fatalf("seeding template page: %v", err)
	}

	resp, err := testhttp.Get(t, client, server.URL+"/_/new?ns="+testNS)
	if err != nil {
		t.Fatalf("POST /_/new: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	if err := resp.Body.Close(); err != nil {
		t.Errorf("closing response body: %v", err)
	}

	now := time.Now()
	tags := wiki.ParseTags(draftField(draftTagsRe, string(body)))

	if want := now.Format("Monday, 2 January 2006"); draftField(draftTitleRe, string(body)) != want {
		t.Errorf("title = %q, want %q", draftField(draftTitleRe, string(body)), want)
	}
	if want := now.Format("2006-01"); len(tags) != 2 || tags[0] != want || tags[1] != "notes" {
		t.Errorf("tags = %v, want [%q notes]", tags, want)
	}
	if want := "Written by admin in notes at " + now.Format("15:04") + "."; !strings.Contains(draftField(draftBodyRe, string(body)), want) {
		t.Errorf("body = %q, want it to contain %q", draftField(draftBodyRe, string(body)), want)
	}
}
