package i18n

import (
	"testing"
	"unicode"
	"unicode/utf8"
)

// exceptions holds the en-GB strings that may start lowercase, keyed by
// message ID with the reason each one is exempt from sentence case.
var exceptions = map[string]string{
	// Statuses and badges shown on their own or after other inline text.
	"admin.sync.not_applicable":     "sync status value",
	"admin.sync.push_mode":          "sync status value",
	"age.just_now":                  "relative time that fills {{.When}} mid-sentence",
	"base.setup.badge_exists":       "badge",
	"base.setup.badge_hidden":       "badge",
	"base.statusline.mode_read":     "status line mode",
	"base.statusline.mode_write":    "status line mode",
	"base.statusline.read_only":     "status line badge",
	"history.current":               "marker next to the current revision",
	"js.sync.state.failed":          "sync state, one short word after an arrow",
	"js.sync.state.ok":              "sync state, one short word after an arrow",
	"js.sync.state.pending":         "sync state, one short word after an arrow",
	"js.verb.current_namespace":     "stand-in namespace name interpolated mid-sentence",
	"namespace.public":              "visibility badge after the page count",
	"namespaces.visibility_private": "visibility badge",
	"namespaces.visibility_public":  "visibility badge",
	// Visibility badges added by the personal-namespaces feature.
	"namespaces.visibility_all_users_read":  "visibility badge",
	"namespaces.visibility_all_users_write": "visibility badge",
	"namespaces.visibility_personal":        "visibility badge",
	"namespaces.visibility_personal_owner":  "visibility badge",
	"namespaces.visibility_specific":        "visibility badge",
	"starting.status":                       "status line",
	"web.pages.health_last_updated":         "follows a stale page link mid-line",
	"web.pages.health_linked_from":          "label after an em dash",
	"web.settings.expires_expired":          "fills {{.Expires}} in the token metadata line",
	"web.settings.expires_never":            "fills {{.Expires}} in the token metadata line",
	"web.settings.secret_not_set":           "row status value",
	"web.settings.secret_set":               "row status value",
	"web.settings.status_context":           "status bar context",

	// Editor status line and screen reader notices.
	"js.editor.current_match":          "screen reader notice",
	"js.editor.draft_saved":            "editor status",
	"js.editor.offline":                "editor status",
	"js.editor.on_line":                "screen reader notice",
	"js.editor.replaced_match_on_line": "screen reader notice",
	"js.editor.replaced_matches":       "screen reader notice",
	"js.editor.uploading":              "toolbar status while attachments upload",
	"js.editor.to":                     "joins two line numbers mid-sentence",

	// Error notices.
	"js.error.delete_failed":   "error notice",
	"js.error.revert_failed":   "error notice",
	"js.error.save_failed":     "error notice",
	"js.error.shutdown_failed": "error notice",
	"js.request_failed":        "error notice",

	// Examples, product name and sample content.
	"login.intro":                                "product name",
	"starting.intro":                             "product name",
	"namespace_edit.name_placeholder":            "placeholder example value (e.g. blog)",
	"oauth_clients.application_name_placeholder": "placeholder example value (e.g.)",
	"settings.tokens.label_placeholder":          "placeholder example value (e.g. my-laptop)",
	"namespace_edit.static_site_note_link":       "link text inside a sentence",
	"namespace_edit.template_link":               "link text inside a sentence",
	"namespace_edit.preview.code":                "sample content in the preview",
	"namespace_edit.preview.folder":              "sample content in the preview",
	"namespace_edit.preview.site":                "sample content in the preview",

	// Filenames and mid-sentence help text.
	"web.setting_info.stored_in.config":      "filename, shown mid-sentence",
	"web.setting_info.stored_in.preferences": "follows 'stored in' mid-sentence",
}

// Source strings must be sentence case: they start with a capital letter
// unless they are listed in exceptions. Translated catalogues are not
// checked, as translations follow their own language's conventions.
func TestSentenceCase(t *testing.T) {
	for key, forms := range catalogues[Default] {
		for form, text := range forms {
			if form == "description" {
				continue
			}
			r, _ := utf8.DecodeRuneInString(text)
			if !unicode.IsLower(r) {
				continue
			}
			if _, ok := exceptions[key]; !ok {
				t.Errorf("%s (%s form) = %q starts lowercase; capitalize it or add it to exceptions with a reason", key, form, text)
			}
		}
	}
	for key := range exceptions {
		if _, ok := catalogues[Default][key]; !ok {
			t.Errorf("exceptions lists %q, which has no %s message", key, Default)
		}
	}
}
