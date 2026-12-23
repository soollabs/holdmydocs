package web

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"

	"hmd/internal/auth"
	"hmd/internal/testhttp"
)

func TestWikiLinkPreviewAndViewFilterForbiddenNamespaces(t *testing.T) {
	app, server, _ := newTestAppFull(t)
	defer server.Close()

	// Create a second private namespace with a page whose title Alice will probe.
	savePage(t, app, "secret/alpha-plan", "# Secret Launch Plan\nConfidential")
	savePage(t, app, testNS+"/probe", "Link to [[Secret Launch Plan]]")
	if err := app.API.RefreshNamespaces(); err != nil {
		t.Fatal(err)
	}

	alice := signIn(t, app, server.URL, "alice", "read", "write")
	if err := app.Auth.GrantUserNamespace("alice", testNS, auth.NamespaceRoleWrite); err != nil {
		t.Fatal(err)
	}

	// Authenticated page view must render the forbidden cross-namespace link as missing.
	status, body := fetch(t, alice, http.MethodGet, server.URL+"/"+testNS+"/probe")
	if status != http.StatusOK {
		t.Fatalf("GET /%s/probe = %d", testNS, status)
	}
	if strings.Contains(body, `href="/secret/alpha-plan"`) {
		t.Errorf("page view leaked forbidden link target in body")
	}

	// Markdown preview endpoint must also hide forbidden link targets.
	csrf := sessionCSRF(t, app, alice, server.URL)
	form := url.Values{"body": {"Check [[Secret Launch Plan]]"}}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/_/api/preview?slug="+testNS+"/probe", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-CSRF-Token", csrf)
	resp, err := alice.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	previewBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /_/api/preview = %d: %s", resp.StatusCode, previewBytes)
	}
	if strings.Contains(string(previewBytes), `href="/secret/alpha-plan"`) {
		t.Errorf("preview endpoint leaked forbidden link target: %s", previewBytes)
	}
}

func TestWriteOnlyUserCanAccessOwnSettingsAndNewPageHrefDoesNotLeak(t *testing.T) {
	app, server, _ := newTestAppFull(t)
	defer server.Close()

	writer := signIn(t, app, server.URL, "writeonly", "write")
	status, body := fetch(t, writer, http.MethodGet, server.URL+"/_/settings/appearance")
	if status != http.StatusOK {
		t.Fatalf("write-only user GET /_/settings/appearance = %d, want 200", status)
	}
	// User has no writable namespaces, so NewPageHref must not leak the default namespace name.
	if strings.Contains(body, `href="/`+testNS+`/new?do=edit"`) {
		t.Errorf("NewPageHref leaked unauthorised namespace %q to user with 0 grants", testNS)
	}
}

func TestNonAdminPersonalNamespaceAndAdminVisibilityFlows(t *testing.T) {
	app, server, adminClient := newTestAppFull(t)
	defer server.Close()

	// Admin creates Alice with personal namespace creation enabled.
	const alicePass = "alice-test-password-long"
	if err := app.Auth.AddUserWithPolicy("alice", alicePass, []string{"read", "write"}, true, nil); err != nil {
		t.Fatal(err)
	}
	alice := signInExisting(t, server.URL, "alice", alicePass)
	aliceCSRF := sessionCSRF(t, app, alice, server.URL)

	// Alice sees the Namespaces settings page and can open the New Namespace form.
	status, body := fetch(t, alice, http.MethodGet, server.URL+"/_/settings/namespaces")
	if status != http.StatusOK || !strings.Contains(body, "/_/settings/namespaces/new") {
		t.Fatalf("alice GET /_/settings/namespaces = %d, missing new button", status)
	}
	status, body = fetch(t, alice, http.MethodGet, server.URL+"/_/settings/namespaces/new")
	if status != http.StatusOK || !strings.Contains(body, `value="all_users"`) || strings.Contains(body, `value="public"`) || strings.Contains(body, "data-ns-user=") {
		t.Fatalf("alice GET /_/settings/namespaces/new = %d (owner should get private or all users only)", status)
	}

	// Alice creates her personal namespace via POST /_/api/namespaces.
	payload, _ := json.Marshal(map[string]any{"name": "alice-personal", "description": "Private desk"})
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/_/api/namespaces", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", aliceCSRF)
	resp, err := alice.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("alice create personal namespace = %d, want 200", resp.StatusCode)
	}

	// Alice can edit /edit, /edit/access and /edit/widgets, but not /edit/published.
	if status, _ := fetch(t, alice, http.MethodGet, server.URL+"/_/settings/namespaces/alice-personal/edit"); status != http.StatusOK {
		t.Errorf("alice GET personal edit = %d, want 200", status)
	}
	if status, _ := fetch(t, alice, http.MethodGet, server.URL+"/_/settings/namespaces/alice-personal/edit/widgets"); status != http.StatusOK {
		t.Errorf("alice GET personal widgets = %d, want 200", status)
	}
	if status, _ := fetch(t, alice, http.MethodGet, server.URL+"/_/settings/namespaces/alice-personal/edit/published"); status != http.StatusNotFound {
		t.Errorf("alice GET personal published = %d, want 404", status)
	}
	if status, _ := fetch(t, alice, http.MethodGet, server.URL+"/_/settings/namespaces/alice-personal/edit/access"); status != http.StatusOK {
		t.Errorf("alice GET personal access = %d, want 200", status)
	}

	// Only an administrator is offered adopting Alice's namespace, and it works.
	accessURL := server.URL + "/_/settings/namespaces/alice-personal/edit/access"
	const adoptAction = `formaction="/_/api/namespaces/adopt"`
	if _, body := fetch(t, alice, http.MethodGet, accessURL); strings.Contains(body, adoptAction) {
		t.Error("owner is offered adopting their own namespace")
	}
	if _, body := fetch(t, adminClient, http.MethodGet, accessURL); !strings.Contains(body, adoptAction) {
		t.Error("admin is not offered adopting a personal namespace")
	}
	adopt, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/_/api/namespaces/adopt", strings.NewReader(`{"name":"alice-personal"}`))
	if err != nil {
		t.Fatal(err)
	}
	adopt.Header.Set("Content-Type", "application/json")
	adopt.Header.Set("X-CSRF-Token", sessionCSRF(t, app, adminClient, server.URL))
	adopted, err := adminClient.Do(adopt)
	if err != nil {
		t.Fatal(err)
	}
	_ = adopted.Body.Close()
	if adopted.StatusCode != http.StatusOK || app.Auth.NamespacePolicy("alice-personal").Owner != "" {
		t.Errorf("admin adopt = %d, owner %q", adopted.StatusCode, app.Auth.NamespacePolicy("alice-personal").Owner)
	}

	// Admin creates a shared namespace using the 3-option visibility payload ("all_users").
	adminCSRF := sessionCSRF(t, app, adminClient, server.URL)
	sharedPayload, _ := json.Marshal(map[string]any{
		"name":           "handbook",
		"visibility":     "all_users",
		"all_users_role": "read",
	})
	req, err = http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/_/api/namespaces", bytes.NewReader(sharedPayload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", adminCSRF)
	resp, err = adminClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin create all_users namespace = %d, want 200", resp.StatusCode)
	}
	// Admin sees the Access tab with all 3 visibility radios.
	status, body = fetch(t, adminClient, http.MethodGet, server.URL+"/_/settings/namespaces/handbook/edit/access")
	if status != http.StatusOK || !strings.Contains(body, `value="all_users"`) || !strings.Contains(body, `value="public"`) || !strings.Contains(body, `value="specific"`) {
		t.Fatalf("admin GET /edit/access = %d, missing visibility radios", status)
	}
	// Alice can view /handbook/ because visibility is all_users.
	if status, _ := fetch(t, alice, http.MethodGet, server.URL+"/handbook/"); status != http.StatusOK {
		t.Errorf("alice GET /handbook/ = %d, want 200", status)
	}
}

func signInExisting(t *testing.T, serverURL, username, password string) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}
	form := url.Values{"username": {username}, "password": {password}}
	resp, err := testhttp.PostForm(t, client, serverURL+"/_/login", form)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login %s = %d", username, resp.StatusCode)
	}
	return client
}

func sessionCSRF(t *testing.T, app *testApp, client *http.Client, serverURL string) string {
	t.Helper()
	u, err := url.Parse(serverURL)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range client.Jar.Cookies(u) {
		if c.Name == "hmd_session" {
			return app.Auth.CSRFToken(c.Value)
		}
	}
	t.Fatal("missing hmd_session cookie")
	return ""
}

func TestReaderIsNotOfferedEditingAndGetsTheForbiddenPage(t *testing.T) {
	app, server, adminClient := newTestAppFull(t)
	defer server.Close()

	payload, _ := json.Marshal(map[string]any{"name": "main"})
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/_/api/namespaces", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", sessionCSRF(t, app, adminClient, server.URL))
	resp, err := adminClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin create namespace = %d", resp.StatusCode)
	}

	const pass = "reader-test-password-long"
	if err := app.Auth.AddUserWithPolicy("reader", pass, []string{"read", "write"}, false, map[string]auth.NamespaceRole{"main": auth.NamespaceRoleRead}); err != nil {
		t.Fatal(err)
	}
	reader := signInExisting(t, server.URL, "reader", pass)

	status, body := fetch(t, reader, http.MethodGet, server.URL+"/main/")
	if status != http.StatusOK {
		t.Fatalf("reader GET /main/ = %d", status)
	}
	if !strings.Contains(body, `window.hmdNamespace = ""`) || strings.Contains(body, `id="edit-page"`) {
		t.Error("reader is offered creating or editing in a read-only namespace")
	}
	status, body = fetch(t, reader, http.MethodGet, server.URL+"/main/new?do=edit")
	if status != http.StatusForbidden || !strings.Contains(body, "<!doctype html>") && !strings.Contains(body, "<!DOCTYPE html>") {
		t.Errorf("reader GET edit = %d, want the rendered 403 page: %.80s", status, body)
	}
}

// TestReadOnlyAccessPageShowsStoredAccess pins that the access page shows the
// real policy and grants when nothing can be saved.
func TestReadOnlyAccessPageShowsStoredAccess(t *testing.T) {
	app, server, client := newTestAppFull(t)
	defer server.Close()
	if err := app.Auth.AddUserWithPolicy("alice", "alice-test-password-long", []string{"read", "write"}, false, nil); err != nil {
		t.Fatal(err)
	}
	if err := app.Auth.SetNamespacePolicy(testNS, auth.NamespacePolicy{
		Access: auth.NamespaceAccessAllUsers, Role: auth.NamespaceRoleWrite,
	}, map[string]auth.NamespaceRole{"alice": auth.NamespaceRoleRead}); err != nil {
		t.Fatal(err)
	}
	cfg := app.Config()
	cfg.ReadOnly = true
	app.SetConfig(cfg)
	status, body := fetch(t, client, http.MethodGet, server.URL+"/_/settings/namespaces/"+testNS+"/edit/access")
	if status != http.StatusOK {
		t.Fatalf("GET access page = %d", status)
	}
	if !strings.Contains(body, `value="all_users" checked`) {
		t.Error("read-only access page does not show the stored visibility")
	}
	_, row, _ := strings.Cut(body, `data-ns-user="alice"`)
	row, _, _ = strings.Cut(row, "</select>")
	if !strings.Contains(row, `value="read" selected`) {
		t.Errorf("read-only access page does not show alice's grant: %s", row)
	}
}
