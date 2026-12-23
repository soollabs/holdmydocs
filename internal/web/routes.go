package web

import (
	"bytes"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"

	"hmd/internal/auth"
	"hmd/internal/wiki"
)

func (app *App) landingPath() string {
	if slug := app.wikiConfig().Landing; slug != "" {
		if namespace, ok := strings.CutSuffix(slug, "/"); ok {
			return wiki.NamespaceURL(namespace)
		}
		return wiki.PageURL(slug)
	}
	if names := app.Namespaces().Names(); len(names) > 0 {
		return wiki.NamespaceURL(names[0])
	}
	return "/_/settings/namespaces"
}

func (app *App) landingPathForUser(username string) string {
	target := app.landingPath()
	if username == "" {
		return target
	}
	reg := app.Namespaces()
	canReadNS := func(ns string) bool {
		return app.Auth.UserCanAccessNamespace(username, ns, auth.ScopeRead, reg[ns].Public)
	}
	landing := app.wikiConfig().Landing
	canReadTarget := false
	if landing != "" {
		if ns, ok := strings.CutSuffix(landing, "/"); ok {
			canReadTarget = canReadNS(ns)
		} else if ns, _ := wiki.NamespaceFor(landing); ns != "" {
			canReadTarget = canReadNS(ns)
		}
	} else if names := reg.Names(); len(names) > 0 {
		canReadTarget = canReadNS(names[0])
	} else {
		canReadTarget = app.Auth.Prefs(username).HasScope(auth.ScopeAdmin) || app.Auth.UserCanCreateNamespace(username)
	}
	if canReadTarget {
		return target
	}
	for _, ns := range reg.Names() {
		if canReadNS(ns) {
			return wiki.NamespaceURL(ns)
		}
	}
	if app.Auth.UserCanCreateNamespace(username) || app.Auth.UserOwnsAnyNamespace(username) {
		return "/_/settings/namespaces"
	}
	return "/_/settings"
}

func (app *App) handleRoot(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, app.landingPathForUser(app.currentUser(r)), http.StatusSeeOther)
}

func (app *App) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /_/live", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /_/ready", app.handleReady)

	mux.HandleFunc("GET /{$}", app.handleRoot)

	mux.HandleFunc("GET /_/new", app.handleNewPage)

	mux.Handle("GET /_/static/", staticFiles())
	// These assets contain the build hash in their own source, so they are
	// rendered rather than served as frozen files. Exact routes outrank the
	// /_/static/ subtree their bytes live under.
	mux.HandleFunc("GET /_/static/sw.js", handleServiceWorker)
	mux.HandleFunc("GET /_/static/style.css", handleStyleSheet)

	mux.HandleFunc("GET /_/login", app.handleLoginGet)
	mux.HandleFunc("POST /_/login", app.handleLoginPost)
	mux.HandleFunc("POST /_/logout", app.handleLogout)
	mux.HandleFunc("GET /_/auth/oidc/login", app.handleOIDCLogin)
	mux.HandleFunc("GET /_/auth/oidc/callback", app.handleOIDCCallback)
	mux.HandleFunc("GET /_/auth/oidc/icon", app.handleOIDCIcon)
	if app.OAuth != nil {
		mux.HandleFunc("GET /_/oauth/authorize", app.handleOAuthAuthorizeGet)
		mux.HandleFunc("POST /_/oauth/authorize", app.handleOAuthAuthorizePost)
	}

	mux.HandleFunc("GET /_/tags", app.handleTagsIndex)
	mux.HandleFunc("GET /_/tags/{tag}", app.handleTagPages)

	mux.HandleFunc("GET /_/settings", app.handleAccountSettingsGet)
	mux.HandleFunc("GET /_/settings/{panel}", app.handleSettingsPanelGet)
	mux.HandleFunc("GET /_/settings/namespaces", app.handleNamespacesGet)
	mux.HandleFunc("GET /_/settings/namespaces/new", app.handleNamespaceNewGet)
	mux.HandleFunc("GET /_/settings/namespaces/{name}/edit", app.handleNamespaceEditGet)
	mux.HandleFunc("GET /_/settings/namespaces/{name}/edit/{section}", app.handleNamespaceEditGet)
	mux.HandleFunc("GET /_/settings/namespaces/{name}/export", app.handleExportNamespace)
	mux.HandleFunc("GET /_/settings/namespaces/{name}/preview", app.handlePreviewExportNamespace)
	// OAuth settings handlers return 404 themselves while OAuth is disabled.
	mux.HandleFunc("GET /_/settings/connections", app.handleConnectionsGet)
	mux.HandleFunc("POST /_/settings/connections/{id}/revoke", app.handleConnectionRevoke)
	mux.HandleFunc("GET /_/settings/oauth-clients", app.handleOAuthClientsGet)
	mux.HandleFunc("POST /_/settings/oauth-clients", app.handleOAuthClientCreate)
	mux.HandleFunc("POST /_/settings/oauth-clients/{id}/disable", app.handleOAuthClientDisable)
	mux.HandleFunc("POST /_/settings/oauth-clients/{id}/delete", app.handleOAuthClientDelete)
	mux.HandleFunc("POST /_/settings/oauth-clients/delete-disabled", app.handleOAuthClientsDeleteDisabled)
	mux.HandleFunc("GET /_/export-preview/{id}/{path...}", app.handleExportPreviewFile)

	mux.HandleFunc("GET /_/search", app.handleSearch)
	if app.apiClient().DocumentsEnabled() {
		mux.HandleFunc("GET /_/search/attachments", app.handleAttachmentSearch)
	}
	mux.HandleFunc("GET /_/health-report", app.handleHealthReport)

	mux.HandleFunc("GET /_/hidden", app.handleHiddenIndex)
	mux.HandleFunc("GET /_/hidden/{path...}", app.handleHiddenGet)

	// The wildcard handler serves content after the reserved routes above.
	// Page mutations live on the JSON surface in httpapi, not here.
	mux.HandleFunc("GET /{path...}", app.handlePageGet)

	return mux
}

// staticFiles serves the embedded assets under /_/static/.
func staticFiles() http.Handler {
	wFS, _ := fs.Sub(webFS, "web/static")
	files := http.StripPrefix("/_/static/", http.FileServerFS(wFS))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// FileServer renders directory listings. Assets are public, but listing
		// embedded directories needlessly advertises every shipped file and can
		// expose one added by mistake in a later build.
		if strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=3600")
		files.ServeHTTP(w, r)
	})
}

func handleServiceWorker(w http.ResponseWriter, r *http.Request) {
	serveVersionedStatic(w, "web/static/sw.js", "text/javascript; charset=utf-8")
}

func handleStyleSheet(w http.ResponseWriter, r *http.Request) {
	serveVersionedStatic(w, "web/static/style.css", "text/css; charset=utf-8")
}

func serveVersionedStatic(w http.ResponseWriter, path, contentType string) {
	body, err := webFS.ReadFile(path)
	if err != nil {
		http.Error(w, "static asset unavailable", http.StatusInternalServerError)
		return
	}
	body = bytes.ReplaceAll(body, []byte("__ASSET_VERSION__"), []byte(staticVersion))
	w.Header().Set("Content-Type", contentType)
	// Versioned URLs are safe to cache, but the service worker script itself
	// must be revalidated so a new build's hash reaches clients.
	if path == "web/static/sw.js" {
		w.Header().Set("Cache-Control", "no-cache")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
	_, _ = w.Write(body)
}

func (app *App) handleReady(w http.ResponseWriter, r *http.Request) {
	slog.Debug("readiness check listing repository")
	if !app.apiClient().Ready() {
		http.Error(w, "not ready", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
}
func reservedPath(path string) bool {
	return path == "_" || strings.HasPrefix(path, "_/")
}
