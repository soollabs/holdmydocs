package api

import (
	"context"

	"hmd/internal/auth"
	"hmd/internal/wiki"
)

// Scope identifies a permission scope required by an operation.
type Scope = auth.Scope

// NamespaceRole and NamespacePolicy re-export per-namespace access types so
// adapters can name them without importing auth.
type NamespaceRole = auth.NamespaceRole
type NamespacePolicy = auth.NamespacePolicy

const (
	NamespaceRoleRead       = auth.NamespaceRoleRead
	NamespaceRoleWrite      = auth.NamespaceRoleWrite
	NamespaceAccessSpecific = auth.NamespaceAccessSpecific
	NamespaceAccessAllUsers = auth.NamespaceAccessAllUsers
)

// Scope constants are re-exported so callers that depend only on api can name
// the built-in scopes without importing auth.
const (
	ScopeRead        = auth.ScopeRead
	ScopeWrite       = auth.ScopeWrite
	ScopeAdmin       = auth.ScopeAdmin
	ScopePreferences = auth.ScopePreferences
)

// Username returns the authenticated principal's username from ctx. It never
// trusts a caller-supplied value: direct Go calls cannot assert identity by
// passing a username. An empty result means the caller is unauthenticated.
func Username(ctx context.Context) (string, bool) {
	if principal, ok := auth.TokenPrincipalFromContext(ctx); ok && principal.User != "" {
		return principal.User, true
	}
	if name := auth.UserFromContext(ctx); name != "" {
		return name, true
	}
	return "", false
}

// AllowNamespace reports whether the caller's token (if any) permits namespace.
// Prefer API.CanReadNamespace / API.CanWriteNamespace for full user+token checks.
func AllowNamespace(ctx context.Context, namespace string) bool {
	return auth.TokenAllowsNamespace(ctx, namespace)
}

// AllowSlug reports whether the caller's token (if any) permits slug.
// Prefer API.CanReadSlug / API.CanWriteSlug for full user+token checks.
func AllowSlug(ctx context.Context, slug string) bool {
	return auth.TokenAllowsSlug(ctx, slug)
}

// HasScope reports whether the caller holds the required scope. Bearer-token
// scopes come from the token principal; session scopes come from the user
// record. Direct calls are checked here, not left to HTTP middleware.
func (a *API) HasScope(ctx context.Context, scope Scope) bool {
	if a.readOnly() && (scope == ScopeWrite || scope == ScopeAdmin) {
		return false
	}
	return a.grantedScope(ctx, scope)
}

// CanViewSettings reports whether the caller holds the admin scope,
// ignoring read-only mode. A read-only instance still shows administrators
// its settings pages, but nothing on them can be saved.
func (a *API) CanViewSettings(ctx context.Context) bool {
	return a.grantedScope(ctx, ScopeAdmin)
}

// CanViewEditor reports whether the caller holds the write scope, ignoring
// read-only mode. A read-only instance, such as a demo, still lets writers try
// the editor, but nothing they type is saved.
func (a *API) CanViewEditor(ctx context.Context) bool {
	return a.grantedScope(ctx, ScopeWrite)
}

// CanReadNamespace reports whether the caller may read pages and metadata in
// namespace, intersecting user grants, namespace policy, public visibility, and
// any bearer-token namespace restrictions.
func (a *API) CanReadNamespace(ctx context.Context, namespace string) bool {
	return a.canAccessNamespace(ctx, namespace, ScopeRead, false)
}

// CanWriteNamespace reports whether the caller may write pages and attachments
// in namespace.
func (a *API) CanWriteNamespace(ctx context.Context, namespace string) bool {
	if a.readOnly() {
		return false
	}
	return a.canAccessNamespace(ctx, namespace, ScopeWrite, false)
}

// CanViewEditorInNamespace reports whether the caller has write access to
// namespace, ignoring read-only mode (for rendering the demo editor).
func (a *API) CanViewEditorInNamespace(ctx context.Context, namespace string) bool {
	return a.canAccessNamespace(ctx, namespace, ScopeWrite, true)
}

func (a *API) canAccessNamespace(ctx context.Context, namespace string, need Scope, ignoreReadOnly bool) bool {
	if !ignoreReadOnly && a.readOnly() && (need == ScopeWrite || need == ScopeAdmin) {
		return false
	}
	if !wiki.ValidNamespaceName(namespace) {
		return false
	}
	isPublic := a.Namespaces()[namespace].Public
	if principal, ok := auth.TokenPrincipalFromContext(ctx); ok {
		if principal.User == "" || !principal.AllowsNamespaceFor(namespace, need) {
			return false
		}
		if a.auth != nil {
			allowPublic := need == ScopeRead && !principal.Restricted() && isPublic
			return a.auth.UserCanAccessNamespace(principal.User, namespace, need, allowPublic)
		}
		return true
	}
	if name := auth.UserFromContext(ctx); name != "" && a.auth != nil {
		allowPublic := need == ScopeRead && isPublic
		return a.auth.UserCanAccessNamespace(name, namespace, need, allowPublic)
	}
	return need == ScopeRead && isPublic
}

// CanReadSlug reports whether the caller may read slug.
func (a *API) CanReadSlug(ctx context.Context, slug string) bool {
	if !wiki.ValidPageSlug(slug) {
		return false
	}
	ns, _ := wiki.NamespaceFor(slug)
	return a.CanReadNamespace(ctx, ns)
}

// CanReadHidden reports whether the caller may read hidden slug (either a
// namespaced hidden page or a root hidden file such as .help.md).
func (a *API) CanReadHidden(ctx context.Context, slug string) bool {
	if !a.HasScope(ctx, ScopeRead) {
		return false
	}
	if wiki.ValidPageSlug(slug) {
		return a.CanReadSlug(ctx, slug)
	}
	return wiki.ValidPageSegment(slug) && AllowSlug(ctx, slug)
}

// CanWriteSlug reports whether the caller may mutate slug.
func (a *API) CanWriteSlug(ctx context.Context, slug string) bool {
	if !wiki.ValidPageSlug(slug) {
		return false
	}
	ns, _ := wiki.NamespaceFor(slug)
	return a.CanWriteNamespace(ctx, ns)
}

// CanCreateNamespace reports whether the caller may explicitly create a new
// namespace. Non-admin creation requires a browser session.
func (a *API) CanCreateNamespace(ctx context.Context) bool {
	if a.readOnly() {
		return false
	}
	if a.HasScope(ctx, ScopeAdmin) {
		return true
	}
	if _, isBearer := auth.TokenPrincipalFromContext(ctx); isBearer {
		return false
	}
	name := auth.UserFromContext(ctx)
	return name != "" && a.auth != nil && a.auth.UserCanCreateNamespace(name)
}

// CanViewNamespacesSettings reports whether the caller should see the
// Namespaces management section in settings.
func (a *API) CanViewNamespacesSettings(ctx context.Context) bool {
	if a.CanViewSettings(ctx) {
		return true
	}
	if _, isBearer := auth.TokenPrincipalFromContext(ctx); isBearer {
		return false
	}
	name := auth.UserFromContext(ctx)
	return name != "" && a.auth != nil && (a.auth.UserCanCreateNamespace(name) || a.auth.UserOwnsAnyNamespace(name))
}

// CanManageNamespace reports whether the caller may change settings or delete
// namespace (admin, or browser session of its personal owner).
func (a *API) CanManageNamespace(ctx context.Context, namespace string) bool {
	if a.readOnly() {
		return false
	}
	return a.canManageNamespace(ctx, namespace)
}

// CanViewNamespaceSettings reports whether the caller may open namespace's
// settings editor, ignoring read-only mode.
func (a *API) CanViewNamespaceSettings(ctx context.Context, namespace string) bool {
	return a.canManageNamespace(ctx, namespace)
}

func (a *API) canManageNamespace(ctx context.Context, namespace string) bool {
	if !wiki.ValidNamespaceName(namespace) {
		return false
	}
	if a.grantedScope(ctx, ScopeAdmin) {
		return AllowNamespace(ctx, namespace)
	}
	if _, isBearer := auth.TokenPrincipalFromContext(ctx); isBearer {
		return false
	}
	name := auth.UserFromContext(ctx)
	return name != "" && a.auth != nil && a.auth.UserCanManageNamespace(name, namespace)
}

// CanEditHidden reports whether the caller may mutate hidden pages (such as
// namespace templates) at slug.
func (a *API) CanEditHidden(ctx context.Context, slug string) bool {
	if a.readOnly() {
		return false
	}
	return a.CanViewHiddenEditor(ctx, slug)
}

// CanViewHiddenEditor reports whether the caller may open the hidden-page
// editor for slug, ignoring read-only mode.
func (a *API) CanViewHiddenEditor(ctx context.Context, slug string) bool {
	if a.grantedScope(ctx, ScopeAdmin) {
		return AllowSlug(ctx, slug)
	}
	if !wiki.ValidPageSlug(slug) {
		return false
	}
	ns, _ := wiki.NamespaceFor(slug)
	return a.canManageNamespace(ctx, ns)
}

// ReadOnly reports whether the instance refuses writes and settings changes.
func (a *API) ReadOnly() bool {
	return a.readOnly()
}

// grantedScope reports whether the principal was granted the scope, before
// read-only mode is applied.
func (a *API) grantedScope(ctx context.Context, scope Scope) bool {
	if principal, ok := auth.TokenPrincipalFromContext(ctx); ok {
		return principal.User != "" && principal.HasScope(scope)
	}
	if name := auth.UserFromContext(ctx); name != "" && a.auth != nil {
		return a.auth.UserExists(name) && a.auth.Prefs(name).HasScope(scope)
	}
	return false
}

// canReadPage includes the deliberate public-page exception, but never widens
// an authenticated principal's scope or namespace policy.
func (a *API) canReadPage(ctx context.Context, slug string) bool {
	return a.CanReadSlug(ctx, slug)
}

func (a *API) requirePageRead(ctx context.Context, slug string) error {
	if !wiki.ValidPageSlug(slug) {
		return InvalidInput("invalid page identifier", nil)
	}
	if a.canReadPage(ctx, slug) {
		return nil
	}
	if _, authenticated := Username(ctx); !authenticated {
		return NotFound("page not found")
	}
	if !a.HasScope(ctx, ScopeRead) {
		return Forbidden("insufficient scope")
	}
	return Forbidden("namespace access denied")
}

func (a *API) requireSlugWrite(ctx context.Context, slug string) error {
	if err := a.RequireScope(ctx, ScopeWrite); err != nil {
		return err
	}
	if !wiki.ValidPageSlug(slug) {
		return InvalidInput("invalid page identifier", nil)
	}
	if !a.CanWriteSlug(ctx, slug) {
		return Forbidden("namespace access denied")
	}
	return nil
}

func (a *API) requireHiddenWrite(ctx context.Context, slug string) error {
	if a.readOnly() {
		return Forbidden("instance is read-only")
	}
	if _, ok := Username(ctx); !ok {
		return Unauthenticated("authentication required")
	}
	if !wiki.ValidPageSlug(slug) {
		return InvalidInput("invalid page identifier", nil)
	}
	if !a.CanEditHidden(ctx, slug) {
		return Forbidden("hidden pages can only be edited by administrators or the namespace owner")
	}
	return nil
}

func (a *API) requireNamespaceExists(namespace string) error {
	if _, ok := a.Namespaces()[namespace]; !ok {
		return InvalidInput("unknown namespace", nil)
	}
	return nil
}

// Repository-wide operations cannot disclose or mutate namespaces outside a
// restricted token's policy. Settings principals are unrestricted by design.
func (a *API) requireGlobalScope(ctx context.Context, scope Scope) error {
	if err := a.RequireScope(ctx, scope); err != nil {
		return err
	}
	if principal, ok := auth.TokenPrincipalFromContext(ctx); ok && principal.Restricted() {
		return Forbidden("namespace-restricted tokens cannot access repository-wide operations")
	}
	return nil
}

// RequireScope returns an unauthenticated or forbidden error unless the caller
// holds the required scope.
func (a *API) RequireScope(ctx context.Context, scope Scope) error {
	if a.readOnly() && (scope == ScopeWrite || scope == ScopeAdmin) {
		return Forbidden("instance is read-only")
	}
	if a.HasScope(ctx, scope) {
		return nil
	}
	if _, ok := Username(ctx); !ok {
		return Unauthenticated("authentication required")
	}
	return Forbidden("insufficient scope")
}

// RequireOwnSettings gates changes to the caller's own account: appearance,
// git author and personal access tokens. Any signed-in browser session may
// make them, whatever its scopes; the admin scope only adds the server panels.
// A token also needs the preferences scope, so by default a token cannot
// change the account or mint more tokens. Read-only mode refuses them all.
func (a *API) RequireOwnSettings(ctx context.Context) error {
	if a.readOnly() {
		return Forbidden("instance is read-only")
	}
	if !a.signedIn(ctx) {
		return Unauthenticated("authentication required")
	}
	if principal, ok := auth.TokenPrincipalFromContext(ctx); ok && !principal.HasScope(ScopePreferences) {
		return Forbidden("insufficient scope")
	}
	return nil
}

// CanChangeOwnSettings reports whether RequireOwnSettings would let the
// caller save their own account settings.
func (a *API) CanChangeOwnSettings(ctx context.Context) bool {
	return a.RequireOwnSettings(ctx) == nil
}

func (a *API) signedIn(ctx context.Context) bool {
	if principal, ok := auth.TokenPrincipalFromContext(ctx); ok {
		return principal.User != ""
	}
	name := auth.UserFromContext(ctx)
	return name != "" && a.auth != nil && a.auth.UserExists(name)
}

func (a *API) readOnly() bool {
	return a.Config().ReadOnly || (a.store != nil && a.store.ReadOnly())
}
