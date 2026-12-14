package web

import (
	"hmd/internal/auth"
	"hmd/internal/testhttp"

	"bytes"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestSkinsNoRawHex checks that skins use palette variables.
func TestSkinsNoRawHex(t *testing.T) {
	css, err := webFS.ReadFile("web/static/skins.css")
	if err != nil {
		t.Fatalf("reading embedded skins.css: %v", err)
	}
	if m := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b`).FindString(string(css)); m != "" {
		t.Errorf("skins.css contains a raw hex colour %q; skins must derive colour from tokens", m)
	}
}

// TestNonPhosphorSkinsHideWikiLinkBrackets checks bracket hiding.
func TestNonPhosphorSkinsHideWikiLinkBrackets(t *testing.T) {
	css, err := webFS.ReadFile("web/static/skins.css")
	if err != nil {
		t.Fatalf("reading embedded skins.css: %v", err)
	}
	if !strings.Contains(string(css), `:root:not([data-skin="phosphor"]) #page-content .wiki .br {
	display: none;
}`) {
		t.Error("non-phosphor skins must hide wiki-link brackets")
	}
}

// TestSkinsKeepOutlineRail checks outline rail visibility.
func TestSkinsKeepOutlineRail(t *testing.T) {
	css, err := webFS.ReadFile("web/static/skins.css")
	if err != nil {
		t.Fatalf("reading embedded skins.css: %v", err)
	}
	for _, name := range skinNames {
		if strings.Contains(string(css), `:root[data-skin="`+name+`"] .toc-rail`) {
			t.Errorf("%s skin hides the fixed outline rail", name)
		}
	}

	for _, widgets := range [][]string{nil, {"outline"}} {
		rail := widgetsForSlot(slotRail, widgets)
		if len(rail) != 1 || rail[0].ID != "outline" {
			t.Errorf("outline rail not fixed for widgets %v", widgets)
		}
	}
}

// TestNoSkinTogglesSettingsWidget checks that settings is not toggleable.
func TestNoSkinTogglesSettingsWidget(t *testing.T) {
	if _, ok := widgets["keys"]; ok {
		t.Error("\"keys\" must not be a toggleable widget; settings must always be visible")
	}
}

// TestSettingsLinkAlwaysRendered checks that settings remains visible.
func TestSettingsLinkAlwaysRendered(t *testing.T) {
	_, server, client := newTestAppFull(t)
	defer server.Close()

	form := url.Values{"skin": {"bare"}}
	resp, err := postJSON(t, client, server.URL+"/_/api/settings/appearance", appearanceJSON(form))
	if err != nil {
		t.Fatalf("setting skin: %v", err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Errorf("closing response body: %v", err)
	}

	rendered, err := testhttp.Get(t, client, server.URL+"/_/settings")
	if err != nil {
		t.Fatalf("GET /settings: %v", err)
	}
	body, err := io.ReadAll(rendered.Body)
	if err := rendered.Body.Close(); err != nil {
		t.Errorf("closing response body: %v", err)
	}
	if err != nil {
		t.Fatalf("reading settings response: %v", err)
	}
	if !bytes.Contains(body, []byte(`href="/_/settings"`)) {
		t.Error("settings link missing from rendered sidebar even with the bare skin's minimal widget set")
	}
}

func TestStaticAssetsUseNetworkFirstCache(t *testing.T) {
	script, err := webFS.ReadFile("web/static/sw.js")
	if err != nil {
		t.Fatalf("reading service worker: %v", err)
	}
	body := string(script)
	// Every precache URL is derived from the build content hash at serve time.
	for _, file := range []string{"style.css", "skins.css", "components.css", "components.js", "app.js", "page.js", "editor.js", "toc.js", "sidebar.js", "manifest.json", "fonts/JetBrainsMono-Regular.woff2", "fonts/JetBrainsMono-Bold.woff2"} {
		if !strings.Contains(body, "'"+file+"'") {
			t.Errorf("service worker does not precache %s", file)
		}
	}
	if !strings.Contains(body, "__ASSET_VERSION__") {
		t.Error("service worker must embed the content-hash placeholder")
	}
	if !strings.Contains(body, "if (response.ok)") {
		t.Error("service worker must not replace valid cached assets with failed responses")
	}
	fetchAt := strings.Index(body, "fetch(e.request)")
	fallbackAt := strings.LastIndex(body, "caches.match(e.request)")
	if fetchAt == -1 || fallbackAt == -1 || fetchAt > fallbackAt {
		t.Error("static asset requests must try the network before the cache fallback")
	}
	if strings.Contains(body, "cached || fetch(e.request)") {
		t.Error("cache-first static assets keep obsolete CSS across deployments")
	}
}

func TestServiceWorkerCarriesContentHash(t *testing.T) {
	app, server, _ := newTestAppFull(t)
	server.Close()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/_/static/sw.js", nil)
	rec := httptest.NewRecorder()
	app.Routes().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /_/static/sw.js = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Errorf("service worker Cache-Control = %q, want revalidation", got)
	}
	body := rec.Body.String()
	if strings.Contains(body, "__ASSET_VERSION__") {
		t.Error("served service worker still contains the version placeholder")
	}
	if !strings.Contains(body, "VERSION = '"+StaticVersion()+"'") {
		t.Error("service worker does not embed the content hash")
	}
	if !strings.Contains(body, "hmd-static-") || !strings.Contains(body, "?v=") {
		t.Error("service worker does not derive its cache name and URLs from the version")
	}
}

func TestStaticAssetsAllowBrowserCaching(t *testing.T) {
	app, server, _ := newTestAppFull(t)
	server.Close()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/_/static/style.css?v=3", nil)
	rec := httptest.NewRecorder()
	app.Routes().ServeHTTP(rec, req)

	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=3600" {
		t.Fatalf("Cache-Control = %q, want browser caching", got)
	}
}

func TestStyleSheetCarriesContentHashForFonts(t *testing.T) {
	app, server, _ := newTestAppFull(t)
	server.Close()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/_/static/style.css?v="+StaticVersion(), nil)
	rec := httptest.NewRecorder()
	app.Routes().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /_/static/style.css = %d, want 200", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "__ASSET_VERSION__") {
		t.Error("served stylesheet still contains the version placeholder")
	}
	for _, font := range []string{"JetBrainsMono-Regular.woff2", "JetBrainsMono-Bold.woff2"} {
		if !strings.Contains(rec.Body.String(), font+"?v="+StaticVersion()) {
			t.Errorf("stylesheet does not version %s", font)
		}
	}
}

func TestStaticAssetURLsUseContentHash(t *testing.T) {
	if !regexp.MustCompile(`^[0-9a-f]{12}$`).MatchString(StaticVersion()) {
		t.Fatalf("StaticVersion = %q, want 12 hex chars", StaticVersion())
	}
	if got, want := staticURL("app.js"), "/_/static/app.js?v="+StaticVersion(); got != want {
		t.Fatalf("staticURL(app.js) = %q, want %q", got, want)
	}

	// Templates must call the static func rather than hardcode a version, so a
	// forgotten bump is impossible.
	for _, path := range []string{
		"web/templates/base.html",
		"web/templates/edit.html",
		"web/templates/namespace-edit.html",
	} {
		body, err := webFS.ReadFile(path)
		if err != nil {
			t.Fatalf("reading %s: %v", path, err)
		}
		if bytes.Contains(body, []byte("?v=")) {
			t.Errorf("%s hardcodes a version query; use {{static ...}}", path)
		}
	}

	base, err := webFS.ReadFile("web/templates/base.html")
	if err != nil {
		t.Fatalf("reading base.html: %v", err)
	}
	for _, name := range []string{"style.css", "skins.css", "components.css", "components.js", "app.js", "page.js", "toc.js", "sidebar.js", "manifest.json", "mermaid.min.js", "sw.js"} {
		if !bytes.Contains(base, []byte(`{{static "`+name+`"}}`)) {
			t.Errorf("base.html does not version %s through static", name)
		}
	}
}

func TestSettingsSkinPreviewAppliesPalette(t *testing.T) {
	template, err := webFS.ReadFile("web/templates/settings.html")
	if err != nil {
		t.Fatalf("reading settings template: %v", err)
	}
	body := string(template)
	for _, required := range []string{
		"function previewPalette(name)",
		"root.style.setProperty('--' + role, values[role])",
		"previewPalette(input.value)",
		"previewPalette(skinPalettes[input.value])",
	} {
		if !strings.Contains(body, required) {
			t.Errorf("settings skin preview missing %q", required)
		}
	}
}

func TestSettingsPalettePreviewTracksThemeAndExplicitChoice(t *testing.T) {
	template, err := webFS.ReadFile("web/templates/settings.html")
	if err != nil {
		t.Fatalf("reading settings template: %v", err)
	}
	body := string(template)
	for _, required := range []string{
		`name="palette_explicit"`,
		`paletteExplicit.value = '1'`,
		`paletteExplicit.value = ''`,
		`window.addEventListener('load'`,
	} {
		if !strings.Contains(body, required) {
			t.Errorf("settings palette preview missing %q", required)
		}
	}
}

func TestThemeConsumersUseSemanticBackgrounds(t *testing.T) {
	css, err := webFS.ReadFile("web/static/style.css")
	if err != nil {
		t.Fatalf("reading style.css: %v", err)
	}
	body := string(css)
	for _, green := range []string{"#16261b", "rgba(86, 211, 100, .12)"} {
		if strings.Contains(body, green) {
			t.Errorf("theme consumer retains the phosphor palette's hard-coded green %s", green)
		}
	}

	base, err := webFS.ReadFile("web/templates/base.html")
	if err != nil {
		t.Fatalf("reading base template: %v", err)
	}
	if !strings.Contains(string(base), "window.HMDSyncThemeColor") {
		t.Error("browser theme colour does not follow the active palette background")
	}
}

func TestSkinPickerInputsAreContained(t *testing.T) {
	css, err := webFS.ReadFile("web/static/style.css")
	if err != nil {
		t.Fatalf("reading style.css: %v", err)
	}
	body := string(css)
	if !strings.Contains(body, ".skin-card,\n.palette-card {\n\tposition: relative;") {
		t.Error("skin card inputs need a positioned containing block")
	}
	if !strings.Contains(body, ".skin-card input,\n.palette-card input {\n\tposition: absolute;\n\tinset: 0;") {
		t.Error("hidden skin inputs must remain inside their cards instead of extending page overflow")
	}
}

// TestNoRawHexInWidgetCSS ensures widget styles use palette variables.
func TestNoRawHexInWidgetCSS(t *testing.T) {
	css, err := webFS.ReadFile("web/static/style.css")
	if err != nil {
		t.Fatalf("reading embedded style.css: %v", err)
	}
	body := string(css)
	start := strings.Index(body, "/* Calendar widget")
	end := strings.Index(body, "/* History page checkboxes")
	if start == -1 || end == -1 || end <= start {
		t.Fatal("could not find the new widget CSS block in style.css (markers moved?)")
	}
	block := body[start:end]
	if m := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b`).FindString(block); m != "" {
		t.Errorf("new widget CSS contains a raw hex colour %q; must derive colour from tokens", m)
	}
}

// TestEditorSyntaxTokensUsePalette checks the editor's markdown token classes
// take their colours from the palette rather than CodeMirror's fixed colours.
func TestEditorSyntaxTokensUsePalette(t *testing.T) {
	css, err := webFS.ReadFile("web/static/style.css")
	if err != nil {
		t.Fatalf("reading embedded style.css: %v", err)
	}
	body := string(css)
	start := strings.Index(body, "/* Editor syntax highlighting")
	end := strings.Index(body, "/* Editor toolbar */")
	if start == -1 || end == -1 || end <= start {
		t.Fatal("could not find the editor syntax highlighting block in style.css (markers moved?)")
	}
	block := body[start:end]
	if m := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b`).FindString(block); m != "" {
		t.Errorf("editor syntax CSS contains a raw hex colour %q; must derive colour from tokens", m)
	}
	for _, class := range []string{".tok-heading", ".tok-emphasis", ".tok-strong", ".tok-link", ".tok-code", ".tok-meta", ".tok-quote", ".tok-labelName"} {
		if !strings.Contains(block, class) {
			t.Errorf("editor syntax CSS is missing a %s rule", class)
		}
	}
	// The marker rule must follow the element rules: it only overrides colour,
	// so it has to win on source order to keep markers muted inside them.
	if meta := strings.Index(block, ".tok-meta"); meta < strings.Index(block, ".tok-heading") {
		t.Error("the .tok-meta rule must come after .tok-heading so markers stay muted")
	}
	app, err := webFS.ReadFile("web/static/app.js")
	if err != nil {
		t.Fatalf("reading embedded app.js: %v", err)
	}
	for _, required := range []string{"HMD.HighlightStyle.define(", "HMD.syntaxHighlighting(editorHighlightStyle)", "HMD.tags.monospace"} {
		if !strings.Contains(string(app), required) {
			t.Errorf("app.js missing %q", required)
		}
	}
	// app.js builds its highlight style from these three, so a re-vendor of the
	// bundle that drops them breaks the editor at runtime. Fail here instead.
	editor, err := webFS.ReadFile("web/static/editor.js")
	if err != nil {
		t.Fatalf("reading embedded editor.js: %v", err)
	}
	export := string(editor)
	if at := strings.LastIndex(export, "window.HMD="); at == -1 {
		t.Fatal("editor.js no longer assigns window.HMD; app.js depends on that export")
	} else {
		export = export[at:]
	}
	for _, required := range []string{"HighlightStyle:", "tags:", "syntaxHighlighting:"} {
		if !strings.Contains(export, required) {
			t.Errorf("editor.js window.HMD export no longer includes %q; app.js needs it", required)
		}
	}
}

// TestSkinsDefined ensures Go and CSS define the same skin names.
func TestSkinsDefined(t *testing.T) {
	css, err := webFS.ReadFile("web/static/skins.css")
	if err != nil {
		t.Fatalf("reading embedded skins.css: %v", err)
	}
	body := string(css)

	for _, name := range skinNames {
		if _, ok := skins[name]; !ok {
			t.Errorf("skin %q listed in skinNames but missing from skins map", name)
		}
		if !strings.Contains(body, `[data-skin="`+name+`"]`) {
			t.Errorf("skin %q listed in skinNames but has no [data-skin=%q] block in skins.css", name, name)
		}
	}
	if len(skinNames) != len(skins) {
		t.Errorf("skinNames has %d entries, skins has %d", len(skinNames), len(skins))
	}

	for _, m := range regexp.MustCompile(`\[data-skin="([\w-]+)"\]`).FindAllStringSubmatch(body, -1) {
		name := m[1]
		found := slices.Contains(skinNames, name)
		if !found {
			t.Errorf("skins.css references unknown skin %q not in skinNames", name)
		}
	}
}

func TestSkinRejectsUnknown(t *testing.T) {
	server, client := newTestApp(t)
	defer server.Close()

	form := url.Values{"skin": {"nope"}}
	resp, err := postJSON(t, client, server.URL+"/_/api/settings/appearance", appearanceJSON(form))
	if err != nil {
		t.Fatalf("POST appearance failed: %v", err)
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
		t.Errorf("Status = %d, want 400", resp.StatusCode)
	}

	resp2, err := testhttp.Get(t, client, server.URL+"/_/settings")
	if err != nil {
		t.Fatalf("GET /settings failed: %v", err)
	}
	{
		response := resp2
		defer func() {
			if err := response.Body.Close(); err != nil {
				t.Errorf("closing settings response body: %v", err)
			}
		}()
	}
	body, _ := io.ReadAll(resp2.Body)
	if bytes.Contains(body, []byte(`value="nope" selected`)) {
		t.Error("rejected skin should not have been persisted")
	}
}

func TestSkinPersists(t *testing.T) {
	server, client := newTestApp(t)
	defer server.Close()

	form := url.Values{"skin": {"soft"}}
	resp, err := postJSON(t, client, server.URL+"/_/api/settings/appearance", appearanceJSON(form))
	if err != nil {
		t.Fatalf("POST appearance failed: %v", err)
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
		t.Errorf("Status = %d, want 200", resp.StatusCode)
	}

	resp2, err := testhttp.Get(t, client, server.URL+"/"+testHome)
	if err != nil {
		t.Fatalf("GET /page/readme failed: %v", err)
	}
	{
		response := resp2
		defer func() {
			if err := response.Body.Close(); err != nil {
				t.Errorf("closing page response body: %v", err)
			}
		}()
	}
	body, _ := io.ReadAll(resp2.Body)
	if !bytes.Contains(body, []byte(`data-skin="soft"`)) {
		t.Errorf("expected data-skin=\"soft\" on rendered page, body: %s", body)
	}
}

// TestUnknownStoredSkinFallsBack checks default fallback behavior.
func TestUnknownStoredSkinFallsBack(t *testing.T) {
	app, server, client := newTestAppFull(t)
	defer server.Close()

	if err := app.Auth.SetPrefs("admin", "", "", "", "junk"); err != nil {
		t.Fatal(err)
	}

	resp, err := testhttp.Get(t, client, server.URL+"/"+testHome)
	if err != nil {
		t.Fatalf("GET /page/readme failed: %v", err)
	}
	{
		response := resp
		defer func() {
			if err := response.Body.Close(); err != nil {
				t.Errorf("closing response body: %v", err)
			}
		}()
	}
	body, _ := io.ReadAll(resp.Body)
	if !bytes.Contains(body, []byte(`data-skin="`+defaultSkin+`"`)) {
		t.Errorf("unknown stored skin should render the default skin, body: %s", body)
	}
}

// TestSkinSwitchResetsPalette checks default palette selection.
func TestSkinSwitchResetsPalette(t *testing.T) {
	app, server, client := newTestAppFull(t)
	defer server.Close()

	resp, err := postJSON(t, client, server.URL+"/_/api/settings/appearance", appearanceJSON(url.Values{
		"skin": {defaultSkin}, "palette": {"dracula"},
	}))
	if err != nil {
		t.Fatalf("setting palette: %v", err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Errorf("closing response body: %v", err)
	}
	if got := app.Auth.Prefs("admin").Palette; got != "dracula" {
		t.Fatalf("palette = %q, want dracula", got)
	}

	resp2, err := postJSON(t, client, server.URL+"/_/api/settings/appearance", appearanceJSON(url.Values{
		"skin": {"newsprint"}, "palette": {"dracula"},
	}))
	if err != nil {
		t.Fatalf("switching skin: %v", err)
	}
	if err := resp2.Body.Close(); err != nil {
		t.Fatalf("closing skin switch response body: %v", err)
	}
	if got := app.Auth.Prefs("admin").Palette; got != skins["newsprint"].Palette {
		t.Errorf("palette after skin switch = %q, want %q", got, skins["newsprint"].Palette)
	}
	rendered, err := testhttp.Get(t, client, server.URL+"/_/settings")
	if err != nil {
		t.Fatalf("rendering switched skin: %v", err)
	}
	body, err := io.ReadAll(rendered.Body)
	if err := rendered.Body.Close(); err != nil {
		t.Fatalf("closing settings response body: %v", err)
	}
	if err != nil {
		t.Fatalf("reading switched skin: %v", err)
	}
	if !strings.Contains(string(body), `data-skin="newsprint"`) ||
		!strings.Contains(string(body), `--primary:#3aa99f;`) {
		t.Errorf("newsprint response did not render its skin and Flexoki primary")
	}

	resp3, err := postJSON(t, client, server.URL+"/_/api/settings/appearance", appearanceJSON(url.Values{
		"skin": {"newsprint"}, "palette": {"nord"},
	}))
	if err != nil {
		t.Fatalf("repicking palette: %v", err)
	}
	if err := resp3.Body.Close(); err != nil {
		t.Fatalf("closing appearance response body: %v", err)
	}
	if got := app.Auth.Prefs("admin").Palette; got != "nord" {
		t.Errorf("palette = %q, want nord: an explicit pick on the same skin must stick", got)
	}
}

func TestSkinSwitchKeepsExplicitPaletteChoice(t *testing.T) {
	app, server, client := newTestAppFull(t)
	defer server.Close()

	resp, err := postJSON(t, client, server.URL+"/_/api/settings/appearance", appearanceJSON(url.Values{
		"skin": {"newsprint"}, "palette": {"nord"}, "palette_explicit": {"1"},
	}))
	if err != nil {
		t.Fatalf("switching skin with explicit palette: %v", err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Errorf("closing response body: %v", err)
	}
	if got := app.Auth.Prefs("admin").Palette; got != "nord" {
		t.Errorf("palette = %q, want nord chosen after the skin", got)
	}
}

// TestSkinDefaultPalettesExist checks that each skin has a valid palette.
func TestSkinDefaultPalettesExist(t *testing.T) {
	for name, s := range skins {
		if s.Palette == "" {
			t.Errorf("skin %q has no default palette", name)
			continue
		}
		if _, ok := themePresets[s.Palette]; !ok {
			t.Errorf("skin %q names palette %q, which is not a preset", name, s.Palette)
		}
	}
}

// relativeLuminance is the WCAG relative luminance of a #rrggbb colour.
func relativeLuminance(t *testing.T, hex string) float64 {
	t.Helper()
	v, err := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 32)
	if err != nil || len(hex) != 7 {
		t.Fatalf("bad colour %q", hex)
	}
	channel := func(shift uint) float64 {
		c := float64((v>>shift)&0xff) / 255
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*channel(16) + 0.7152*channel(8) + 0.0722*channel(0)
}

func contrastRatio(t *testing.T, a, b string) float64 {
	t.Helper()
	la, lb := relativeLuminance(t, a), relativeLuminance(t, b)
	return (math.Max(la, lb) + 0.05) / (math.Min(la, lb) + 0.05)
}

// Every palette keeps its text colours at WCAG AA (4.5:1) on the surface,
// and button text readable on the primary fill, in both modes.
func TestPalettesMeetTextContrast(t *testing.T) {
	for name, preset := range themePresets {
		for mode, colours := range map[string]map[string]string{"dark": preset.Dark, "light": preset.Light} {
			for _, key := range []string{"fg", "fg-muted", "fg-faint", "primary", "accent", "danger", "warning"} {
				if got := contrastRatio(t, colours[key], colours["surface"]); got < 4.5 {
					t.Errorf("%s %s %s %s on surface %s = %.2f:1, want at least 4.5:1", name, mode, key, colours[key], colours["surface"], got)
				}
			}
			if got := contrastRatio(t, colours["accent-fg"], colours["primary"]); got < 4.5 {
				t.Errorf("%s %s button text %s on primary %s = %.2f:1, want at least 4.5:1", name, mode, colours["accent-fg"], colours["primary"], got)
			}
		}
	}
}

func TestRemovedPaletteFallsBackToSkinPalette(t *testing.T) {
	s := skins["newsprint"]
	if got := effectivePalette(auth.UserRecord{Palette: "monokai"}, s); got != s.Palette {
		t.Errorf("effective palette for removed monokai = %q, want the skin's %q", got, s.Palette)
	}
	if got := effectivePalette(auth.UserRecord{Palette: "nord"}, s); got != "nord" {
		t.Errorf("effective palette for chosen nord = %q, want nord", got)
	}
}
