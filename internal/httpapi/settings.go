package httpapi

import (
	"context"
	"net/http"
	"time"

	"hmd/internal/api"
	"hmd/internal/auth"
)

// okResult is the JSON body of a mutation that has nothing else to report.
type okResult struct {
	OK bool `json:"ok"`
}

// serverSettingsInput is the JSON body of the install-wide configuration form:
// values keyed by config.yaml setting key; null resets a key to its default.
type serverSettingsInput struct {
	Settings map[string]any `json:"settings"`
}

// serverSettingsResult reports a saved configuration and the setting keys
// that take effect only after a restart.
type serverSettingsResult struct {
	OK             bool     `json:"ok"`
	PendingRestart []string `json:"pending_restart"`
}

// saveServerSettings persists the install-wide configuration.
func (h *Handlers) saveServerSettings(ctx context.Context, in serverSettingsInput) (serverSettingsResult, error) {
	if err := h.api.SaveServerSettings(ctx, api.ServerSettingsInput{Values: in.Settings}); err != nil {
		return serverSettingsResult{}, err
	}
	pending := []string{}
	for _, s := range h.api.PendingRestart() {
		pending = append(pending, s.Key)
	}
	return serverSettingsResult{OK: true, PendingRestart: pending}, nil
}

// appearanceInput is the JSON body of the per-user appearance form. The
// browser resolves a skin switch's palette reset and reports the palette it
// actually intends with PaletteExplicit.
type appearanceInput struct {
	Palette         string `json:"palette"`
	FontUI          string `json:"font_ui"`
	FontMono        string `json:"font_mono"`
	Skin            string `json:"skin"`
	PaletteExplicit bool   `json:"palette_explicit"`
}

// setAppearance stores the caller's appearance preferences.
func (h *Handlers) setAppearance(ctx context.Context, in appearanceInput) (okResult, error) {
	if err := h.api.SetAppearance(ctx, in.Palette, in.FontUI, in.FontMono, in.Skin, in.PaletteExplicit); err != nil {
		return okResult{}, err
	}
	return okResult{OK: true}, nil
}

// authorInput is the JSON body of the per-user git author form.
type authorInput struct {
	GitAuthor string `json:"git_author"`
}

// setGitAuthor stores the caller's git author override.
func (h *Handlers) setGitAuthor(ctx context.Context, in authorInput) (okResult, error) {
	if err := h.api.SetGitAuthor(ctx, in.GitAuthor); err != nil {
		return okResult{}, err
	}
	return okResult{OK: true}, nil
}

// noneIn is the empty JSON body of a mutation that takes no input.
type noneIn struct{}

// exportServerConfig bakes the resolved runtime configuration into the file.
func (h *Handlers) exportServerConfig(ctx context.Context, _ noneIn) (okResult, error) {
	if err := h.api.ExportServerConfig(ctx); err != nil {
		return okResult{}, err
	}
	return okResult{OK: true}, nil
}

// wikiConfigInput is the JSON body of the repository-level wiki settings form.
type wikiConfigInput struct {
	SiteName string `json:"site_name"`
	Landing  string `json:"landing"`
}

// saveWikiConfig persists the repository landing and site title.
func (h *Handlers) saveWikiConfig(ctx context.Context, in wikiConfigInput) (okResult, error) {
	if err := h.api.SaveWikiConfig(ctx, api.WikiConfigInput{Landing: in.Landing, SiteName: in.SiteName}); err != nil {
		return okResult{}, err
	}
	return okResult{OK: true}, nil
}

// resetHelp rewrites the built-in help guide.
func (h *Handlers) resetHelp(ctx context.Context, _ noneIn) (okResult, error) {
	if err := h.api.ResetHelp(ctx); err != nil {
		return okResult{}, err
	}
	return okResult{OK: true}, nil
}

// shutdown stops the process after the response is sent.
func (h *Handlers) shutdown(ctx context.Context, _ noneIn) (okResult, error) {
	if err := h.api.Shutdown(ctx); err != nil {
		return okResult{}, err
	}
	return okResult{OK: true}, nil
}

// rerunSetup requests the first-run setup wizard on the next navigation.
func (h *Handlers) rerunSetup(ctx context.Context, _ noneIn) (okResult, error) {
	if err := h.api.RerunSetup(ctx); err != nil {
		return okResult{}, err
	}
	return okResult{OK: true}, nil
}

// migrateAttachments moves attachments from the old top-level layout into
// their namespaces.
func (h *Handlers) migrateAttachments(ctx context.Context, _ noneIn) (okResult, error) {
	if _, err := h.api.MigrateAttachments(ctx); err != nil {
		return okResult{}, err
	}
	return okResult{OK: true}, nil
}

// deleteOrphanedAttachmentsInput names the gone namespace whose old
// attachments to delete.
type deleteOrphanedAttachmentsInput struct {
	Namespace string `json:"namespace"`
}

// deleteOrphanedAttachments deletes the old-layout attachments of a namespace
// that no longer exists.
func (h *Handlers) deleteOrphanedAttachments(ctx context.Context, in deleteOrphanedAttachmentsInput) (okResult, error) {
	if _, err := h.api.DeleteOrphanedAttachments(ctx, in.Namespace); err != nil {
		return okResult{}, err
	}
	return okResult{OK: true}, nil
}

// createUserInput is the JSON body of the admin "create user" form.
type createUserInput struct {
	Name                string            `json:"name"`
	Password            string            `json:"password"`
	Scopes              []string          `json:"scopes"`
	CanCreateNamespaces bool              `json:"can_create_namespaces"`
	NamespaceGrants     map[string]string `json:"namespace_grants"`
}

func parseNamespaceRoleMap(raw map[string]string) (map[string]auth.NamespaceRole, error) {
	if raw == nil {
		return nil, nil
	}
	out := make(map[string]auth.NamespaceRole, len(raw))
	for ns, val := range raw {
		role := auth.NamespaceRole(val)
		if role == "" {
			continue
		}
		if !role.Valid() {
			return nil, api.InvalidInput("invalid namespace role", nil)
		}
		out[ns] = role
	}
	return out, nil
}

// createUser adds a user with the given scopes and optional namespace policy.
func (h *Handlers) createUser(ctx context.Context, in createUserInput) (okResult, error) {
	grants, err := parseNamespaceRoleMap(in.NamespaceGrants)
	if err != nil {
		return okResult{}, err
	}
	if err := h.api.CreateUserWithPolicy(ctx, in.Name, in.Password, in.Scopes, in.CanCreateNamespaces, grants); err != nil {
		return okResult{}, err
	}
	return okResult{OK: true}, nil
}

// setUserScopesInput is the JSON body of the admin scope-update form.
type setUserScopesInput struct {
	Name                string            `json:"name"`
	Scopes              []string          `json:"scopes"`
	CanCreateNamespaces *bool             `json:"can_create_namespaces"`
	NamespaceGrants     map[string]string `json:"namespace_grants"`
}

// setUserScopes replaces a user's scopes and optional namespace policy.
func (h *Handlers) setUserScopes(ctx context.Context, in setUserScopesInput) (okResult, error) {
	grants, err := parseNamespaceRoleMap(in.NamespaceGrants)
	if err != nil {
		return okResult{}, err
	}
	if err := h.api.SetUserPolicy(ctx, in.Name, in.Scopes, in.CanCreateNamespaces, grants); err != nil {
		return okResult{}, err
	}
	return okResult{OK: true}, nil
}

// createTokenInput is the JSON body of the personal access token form. Expiry
// is the form's choice key; the adapter maps it to an absolute time.
type createTokenInput struct {
	Label           string            `json:"label"`
	Expiry          string            `json:"expiry"`
	Scopes          []string          `json:"scopes"`
	Namespaces      []string          `json:"namespaces"`
	NamespaceGrants map[string]string `json:"namespace_grants"`
}

// tokenCreated is the JSON result of a minted token, shown exactly once.
type tokenCreated struct {
	Token string `json:"token"`
}

// createToken mints a personal access token for the caller.
func (h *Handlers) createToken(ctx context.Context, in createTokenInput) (tokenCreated, error) {
	ttl, ok := api.TokenTTLs[in.Expiry]
	if !ok {
		ttl = api.TokenTTLs["30d"]
	}
	var expires time.Time
	if ttl > 0 {
		expires = time.Now().Add(ttl)
	}
	grants, err := parseNamespaceRoleMap(in.NamespaceGrants)
	if err != nil {
		return tokenCreated{}, err
	}
	token, err := h.api.CreateTokenWithGrants(ctx, in.Label, expires, in.Scopes, in.Namespaces, grants)
	if err != nil {
		return tokenCreated{}, err
	}
	return tokenCreated{Token: token}, nil
}

// revokeTokenInput is the JSON body of the token revoke form.
type revokeTokenInput struct {
	Label string `json:"label"`
}

// revokeToken removes one of the caller's personal access tokens.
func (h *Handlers) revokeToken(ctx context.Context, in revokeTokenInput) (okResult, error) {
	if err := h.api.RevokeToken(ctx, in.Label); err != nil {
		return okResult{}, err
	}
	return okResult{OK: true}, nil
}

// setupInput is the JSON body of the first-run setup wizard.
type setupInput struct {
	Action           string `json:"action"`
	SetupWiki        bool   `json:"setup_wiki"`
	DefaultNamespace string `json:"default_namespace"`
	NewNamespace     string `json:"new_namespace"`
	SiteName         string `json:"site_name"`
	AddNamespace     bool   `json:"add_namespace"`
	Namespace        string `json:"namespace"`
	AddHelp          bool   `json:"add_help"`
}

// completeSetup applies the first-run setup wizard's selected seeds.
func (h *Handlers) completeSetup(ctx context.Context, in setupInput) (okResult, error) {
	if err := h.api.CompleteFirstRunSetup(ctx, api.FirstRunSetupInput{
		Action:           in.Action,
		SetupWiki:        in.SetupWiki,
		DefaultNamespace: in.DefaultNamespace,
		NewNamespace:     in.NewNamespace,
		SiteName:         in.SiteName,
		AddNamespace:     in.AddNamespace,
		Namespace:        in.Namespace,
		AddHelp:          in.AddHelp,
	}); err != nil {
		return okResult{}, err
	}
	return okResult{OK: true}, nil
}

// registerSettings mounts the settings, admin and setup mutation endpoints.
func (h *Handlers) registerSettings(mux *http.ServeMux) {
	h.registerJSON(mux, "POST /_/api/settings/users/delete", h.deleteUser)
	h.registerJSON(mux, "POST /_/api/settings/users/password", h.resetUserPassword)
	h.registerJSON(mux, "POST /_/api/settings/password", h.changeOwnPassword)
	h.registerJSON(mux, "POST /_/api/settings/server", h.saveServerSettings)
	h.registerJSON(mux, "POST /_/api/settings/appearance", h.setAppearance)
	h.registerJSON(mux, "POST /_/api/settings/author", h.setGitAuthor)
	h.registerJSON(mux, "POST /_/api/settings/export", h.exportServerConfig)
	h.registerJSON(mux, "POST /_/api/settings/wiki", h.saveWikiConfig)
	h.registerJSON(mux, "POST /_/api/settings/help/reset", h.resetHelp)
	h.registerJSON(mux, "POST /_/api/settings/setup", h.rerunSetup)
	h.registerJSON(mux, "POST /_/api/settings/attachments/migrate", h.migrateAttachments)
	h.registerJSON(mux, "POST /_/api/settings/attachments/delete", h.deleteOrphanedAttachments)
	h.registerJSON(mux, "POST /_/api/settings/shutdown", h.shutdown)
	h.registerJSON(mux, "POST /_/api/settings/users", h.createUser)
	h.registerJSON(mux, "POST /_/api/settings/users/scopes", h.setUserScopes)
	h.registerJSON(mux, "POST /_/api/settings/tokens", h.createToken)
	h.registerJSON(mux, "POST /_/api/settings/tokens/revoke", h.revokeToken)
	h.registerJSON(mux, "POST /_/api/setup", h.completeSetup)
}

type userPasswordInput struct {
	Name     string `json:"name"`
	Password string `json:"password"`
}

type ownPasswordInput struct {
	Current  string `json:"current"`
	Password string `json:"password"`
}

type deleteUserInput struct {
	Name string `json:"name"`
}

func (h *Handlers) deleteUser(ctx context.Context, in deleteUserInput) (okResult, error) {
	err := h.api.DeleteUser(ctx, in.Name)
	return okResult{OK: err == nil}, err
}

func (h *Handlers) resetUserPassword(ctx context.Context, in userPasswordInput) (okResult, error) {
	err := h.api.ResetUserPassword(ctx, in.Name, in.Password)
	return okResult{OK: err == nil}, err
}

func (h *Handlers) changeOwnPassword(ctx context.Context, in ownPasswordInput) (okResult, error) {
	err := h.api.ChangeOwnPassword(ctx, in.Current, in.Password, auth.SessionFromContext(ctx))
	return okResult{OK: err == nil}, err
}
