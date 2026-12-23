package auth

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
)

// NamespaceRole is the level of access granted to a single namespace.
type NamespaceRole string

const (
	NamespaceRoleRead  NamespaceRole = "read"
	NamespaceRoleWrite NamespaceRole = "write"
)

// NamespaceAccessSpecific restricts signed-in access to admins and users with
// an explicit grant. NamespaceAccessAllUsers grants every signed-in user at
// least the policy's Role (capped by their global scopes).
const (
	NamespaceAccessSpecific = "specific"
	NamespaceAccessAllUsers = "all_users"
)

// MaxPersonalNamespacesPerUser caps how many personal namespaces a non-admin
// user may own at once.
const MaxPersonalNamespacesPerUser = 10

// ErrPersonalNamespaceLimit is returned when a non-admin user has reached their
// personal namespace cap.
var ErrPersonalNamespaceLimit = errors.New("personal namespace limit reached")

// ValidNamespaceRole reports whether role is "read" or "write".
func ValidNamespaceRole(role NamespaceRole) bool {
	return role == NamespaceRoleRead || role == NamespaceRoleWrite
}

// Valid reports whether r is "read" or "write".
func (r NamespaceRole) Valid() bool {
	return ValidNamespaceRole(r)
}

// Allows reports whether this namespace role permits the requested action scope.
func (r NamespaceRole) Allows(need Scope) bool {
	switch need {
	case scopeRead:
		return r == NamespaceRoleRead || r == NamespaceRoleWrite
	case scopeWrite:
		return r == NamespaceRoleWrite
	default:
		return false
	}
}

// NamespaceAccess stores a non-admin user's per-namespace role grants.
// A nil NamespaceAccess on a stored record means it predates per-user namespace
// access and has not yet been migrated.
type NamespaceAccess struct {
	Mode   string                   `json:"mode"`
	Grants map[string]NamespaceRole `json:"grants,omitempty"`
}

// NamespacePolicy stores signed-in access policy for one namespace in private
// AppDir state (namespaces.json), separate from the Git-backed .namespace.yaml.
type NamespacePolicy struct {
	Access string        `json:"access"`
	Role   NamespaceRole `json:"role,omitempty"`
	Owner  string        `json:"owner,omitempty"`
}

func defaultNamespacePolicy() NamespacePolicy {
	return NamespacePolicy{Access: NamespaceAccessSpecific}
}

func normaliseNamespaceGrants(grants map[string]NamespaceRole) (map[string]NamespaceRole, error) {
	if len(grants) == 0 {
		return nil, nil
	}
	out := make(map[string]NamespaceRole, len(grants))
	for rawNS, role := range grants {
		ns := strings.TrimSpace(rawNS)
		if !validNamespaceName(ns) {
			return nil, fmt.Errorf("invalid namespace %q", ns)
		}
		if !ValidNamespaceRole(role) {
			return nil, fmt.Errorf("invalid namespace role %q", role)
		}
		out[ns] = role
	}
	return out, nil
}

func normaliseNamespaceAccess(access *NamespaceAccess) (*NamespaceAccess, error) {
	if access == nil {
		return nil, nil
	}
	mode := strings.TrimSpace(access.Mode)
	if mode != "all" && mode != "selected" {
		return nil, fmt.Errorf("invalid namespace access mode %q", access.Mode)
	}
	grants, err := normaliseNamespaceGrants(access.Grants)
	if err != nil {
		return nil, err
	}
	if mode == "all" {
		grants = nil
	}
	return &NamespaceAccess{Mode: mode, Grants: grants}, nil
}

func normaliseNamespacePolicy(policy NamespacePolicy) (NamespacePolicy, error) {
	access := strings.TrimSpace(policy.Access)
	if access == "" {
		access = NamespaceAccessSpecific
	}
	if access != NamespaceAccessSpecific && access != NamespaceAccessAllUsers {
		return NamespacePolicy{}, fmt.Errorf("invalid namespace access %q", policy.Access)
	}
	role := policy.Role
	if access == NamespaceAccessAllUsers {
		if role == "" {
			role = NamespaceRoleRead
		}
		if !ValidNamespaceRole(role) {
			return NamespacePolicy{}, fmt.Errorf("invalid namespace role %q", role)
		}
	} else {
		role = ""
	}
	owner := strings.TrimSpace(policy.Owner)
	if owner != "" && !validUsername(owner) {
		return NamespacePolicy{}, fmt.Errorf("invalid namespace owner %q", owner)
	}
	return NamespacePolicy{Access: access, Role: role, Owner: owner}, nil
}

func cloneNamespaceGrants(grants map[string]NamespaceRole) map[string]NamespaceRole {
	if grants == nil {
		return nil
	}
	return maps.Clone(grants)
}

func cloneNamespaceAccess(access *NamespaceAccess) *NamespaceAccess {
	if access == nil {
		return nil
	}
	return &NamespaceAccess{Mode: access.Mode, Grants: cloneNamespaceGrants(access.Grants)}
}

func sortedGrantNamespaces(grants map[string]NamespaceRole) []string {
	if len(grants) == 0 {
		return nil
	}
	names := make([]string, 0, len(grants))
	for ns := range grants {
		names = append(names, ns)
	}
	sort.Strings(names)
	return names
}

func (a *Auth) loadNamespacePolicies() error {
	if err := tightenRegularFile(a.namespacesFile); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("checking namespaces file: %w", err)
	}
	data, err := os.ReadFile(a.namespacesFile)
	if err != nil {
		return fmt.Errorf("reading namespaces file: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	raw := make(map[string]NamespacePolicy)
	if err := decoder.Decode(&raw); err != nil {
		return fmt.Errorf("unmarshalling namespaces: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("unmarshalling namespaces: trailing data")
	}
	for ns, policy := range raw {
		if !validNamespaceName(ns) {
			return fmt.Errorf("invalid namespace %q in namespaces file", ns)
		}
		normalised, err := normaliseNamespacePolicy(policy)
		if err != nil {
			return fmt.Errorf("namespace %q policy: %w", ns, err)
		}
		a.nsPolicies[ns] = normalised
	}
	return nil
}

func (a *Auth) saveNamespacePoliciesLocked() error {
	data, err := json.MarshalIndent(a.nsPolicies, "", "  ")
	if err != nil {
		return fmt.Errorf("marshalling namespaces: %w", err)
	}
	tmpFile := a.namespacesFile + ".tmp"
	if err := os.WriteFile(tmpFile, data, 0600); err != nil {
		return fmt.Errorf("writing namespaces tmp file: %w", err)
	}
	if err := os.Rename(tmpFile, a.namespacesFile); err != nil {
		return fmt.Errorf("renaming namespaces tmp file: %w", err)
	}
	return nil
}

// MigrateNamespaceAccess upgrades legacy non-admin user records (those without
// an explicit NamespaceAccess policy) by snapshotting every currently existing
// namespace into their grant map, so upgrades never lock out existing users
// while keeping newly created namespaces private by default.
func (a *Auth) MigrateNamespaceAccess(existingNamespaces []string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	changed := false
	for name, rec := range a.users {
		if rec.hasScope(scopeAdmin) || rec.NamespaceAccess != nil {
			continue
		}
		role := NamespaceRoleRead
		if rec.hasScope(scopeWrite) {
			role = NamespaceRoleWrite
		}
		grants := make(map[string]NamespaceRole, len(existingNamespaces))
		for _, ns := range existingNamespaces {
			if validNamespaceName(ns) {
				grants[ns] = role
			}
		}
		rec.NamespaceAccess = &NamespaceAccess{Mode: "selected", Grants: grants}
		a.users[name] = rec
		changed = true
	}
	if !changed {
		return nil
	}
	if err := a.save(); err != nil {
		return err
	}
	slog.Info("migrated legacy users to per-namespace access", "namespaces", len(existingNamespaces))
	return nil
}

// NamespacePolicy returns the stored signed-in access policy for ns, or the
// fail-closed default ("specific") when none is recorded.
func (a *Auth) NamespacePolicy(ns string) NamespacePolicy {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if policy, ok := a.nsPolicies[ns]; ok {
		return policy
	}
	return defaultNamespacePolicy()
}

// AllNamespacePolicies returns a copy of every stored namespace policy.
func (a *Auth) AllNamespacePolicies() map[string]NamespacePolicy {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return maps.Clone(a.nsPolicies)
}

// NamespaceUserGrants returns every non-admin user's explicit role grant for ns.
func (a *Auth) NamespaceUserGrants(ns string) map[string]NamespaceRole {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make(map[string]NamespaceRole)
	for name, rec := range a.users {
		if rec.hasScope(scopeAdmin) || rec.NamespaceAccess == nil {
			continue
		}
		if role, ok := rec.NamespaceAccess.Grants[ns]; ok {
			out[name] = role
		}
	}
	return out
}

// SetNamespacePolicy stores ns's signed-in access policy and, when userGrants
// is non-nil, replaces every non-admin user's explicit grant for ns.
func (a *Auth) SetNamespacePolicy(ns string, policy NamespacePolicy, userGrants map[string]NamespaceRole) error {
	if !validNamespaceName(ns) {
		return fmt.Errorf("invalid namespace %q", ns)
	}
	normalised, err := normaliseNamespacePolicy(policy)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for username, role := range userGrants {
		if _, ok := a.users[username]; !ok {
			return fmt.Errorf("unknown user %q", username)
		}
		if role != "" && !ValidNamespaceRole(role) {
			return fmt.Errorf("invalid namespace role %q", role)
		}
	}
	a.nsPolicies[ns] = normalised
	if err := a.saveNamespacePoliciesLocked(); err != nil {
		return err
	}
	if userGrants == nil {
		return nil
	}
	usersChanged := false
	for username, rec := range a.users {
		if rec.hasScope(scopeAdmin) {
			continue
		}
		role := userGrants[username]
		if rec.NamespaceAccess == nil {
			rec.NamespaceAccess = &NamespaceAccess{Mode: "selected", Grants: map[string]NamespaceRole{}}
			usersChanged = true
		}
		if role == "" {
			if _, had := rec.NamespaceAccess.Grants[ns]; had {
				delete(rec.NamespaceAccess.Grants, ns)
				usersChanged = true
			}
		} else {
			if rec.NamespaceAccess.Grants == nil {
				rec.NamespaceAccess.Grants = make(map[string]NamespaceRole)
			}
			if rec.NamespaceAccess.Grants[ns] != role {
				rec.NamespaceAccess.Grants[ns] = role
				usersChanged = true
			}
		}
		a.users[username] = rec
	}
	if usersChanged {
		return a.save()
	}
	return nil
}

// RegisterPersonalNamespace records a personal namespace owned by owner and
// grants owner write access to it.
func (a *Auth) RegisterPersonalNamespace(owner, ns string) error {
	if !validNamespaceName(ns) {
		return fmt.Errorf("invalid namespace %q", ns)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	rec, ok := a.users[owner]
	if !ok {
		return fmt.Errorf("unknown user %q", owner)
	}
	if !rec.hasScope(scopeAdmin) {
		if !rec.CanCreateNamespaces || !rec.hasScope(scopeWrite) {
			return fmt.Errorf("user %q cannot create personal namespaces", owner)
		}
		if a.ownedNamespaceCountLocked(owner) >= MaxPersonalNamespacesPerUser {
			return ErrPersonalNamespaceLimit
		}
	}
	a.nsPolicies[ns] = NamespacePolicy{Access: NamespaceAccessSpecific, Owner: owner}
	if err := a.saveNamespacePoliciesLocked(); err != nil {
		return err
	}
	if rec.hasScope(scopeAdmin) {
		return nil
	}
	if rec.NamespaceAccess == nil {
		rec.NamespaceAccess = &NamespaceAccess{Mode: "selected", Grants: map[string]NamespaceRole{}}
	}
	if rec.NamespaceAccess.Grants == nil {
		rec.NamespaceAccess.Grants = make(map[string]NamespaceRole)
	}
	rec.NamespaceAccess.Grants[ns] = NamespaceRoleWrite
	a.users[owner] = rec
	return a.save()
}

// ClearNamespaceOwner turns a personal namespace into an administrator-managed
// one. Access policy and user grants, including the former owner's, are kept.
func (a *Auth) ClearNamespaceOwner(ns string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	policy, ok := a.nsPolicies[ns]
	if !ok || policy.Owner == "" {
		return nil
	}
	policy.Owner = ""
	a.nsPolicies[ns] = policy
	return a.saveNamespacePoliciesLocked()
}

// DeleteNamespacePolicy removes ns's policy and purges it from every user's
// namespace grant list.
func (a *Auth) DeleteNamespacePolicy(ns string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, existed := a.nsPolicies[ns]; existed {
		delete(a.nsPolicies, ns)
		if err := a.saveNamespacePoliciesLocked(); err != nil {
			return err
		}
	}
	usersChanged := false
	for username, rec := range a.users {
		if rec.NamespaceAccess != nil {
			if _, had := rec.NamespaceAccess.Grants[ns]; had {
				delete(rec.NamespaceAccess.Grants, ns)
				a.users[username] = rec
				usersChanged = true
			}
		}
	}
	if usersChanged {
		return a.save()
	}
	return nil
}

// AddUserWithPolicy creates a user with its scopes, personal-namespace flag,
// and initial namespace grants in one persisted update.
func (a *Auth) AddUserWithPolicy(name, password string, scopes []string, canCreateNS bool, grants map[string]NamespaceRole) error {
	normalised, err := normaliseScopes(scopes, allScopes)
	if err != nil {
		return err
	}
	if len(normalised) == 0 {
		return fmt.Errorf("user scopes cannot be empty")
	}
	normalisedGrants, err := normaliseNamespaceGrants(grants)
	if err != nil {
		return err
	}
	var access *NamespaceAccess
	if !slices.Contains(normalised, string(scopeAdmin)) {
		access = &NamespaceAccess{Mode: "selected", Grants: normalisedGrants}
	} else {
		canCreateNS = false
	}
	return a.addUserFull(name, password, normalised, canCreateNS, access)
}

// SetUserPolicy updates a user's scopes, personal-namespace permission, and
// namespace grants. When grants is nil, existing namespace grants are kept.
// When canCreateNS is nil, the existing flag is kept.
func (a *Auth) SetUserPolicy(name string, scopes []string, canCreateNS *bool, grants map[string]NamespaceRole) error {
	if len(scopes) == 0 {
		return fmt.Errorf("user scopes cannot be empty")
	}
	normalisedScopes, err := normaliseScopes(scopes, allScopes)
	if err != nil {
		return fmt.Errorf("unknown scope in %v (want read, write, admin): %w", scopes, err)
	}
	var normalisedGrants map[string]NamespaceRole
	if grants != nil {
		normalisedGrants, err = normaliseNamespaceGrants(grants)
		if err != nil {
			return err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	rec, ok := a.users[name]
	if !ok {
		return fmt.Errorf("unknown user %q", name)
	}
	isAdmin := slices.Contains(normalisedScopes, string(scopeAdmin))
	if rec.hasScope(scopeAdmin) && !isAdmin && a.adminCountLocked(name) == 0 {
		return ErrLastAdmin
	}
	rec.Scopes = normalisedScopes
	if isAdmin {
		rec.NamespaceAccess = nil
		rec.CanCreateNamespaces = false
	} else {
		if rec.NamespaceAccess == nil {
			rec.NamespaceAccess = &NamespaceAccess{Mode: "selected"}
		}
		if grants != nil {
			rec.NamespaceAccess = &NamespaceAccess{Mode: "selected", Grants: normalisedGrants}
		}
		if canCreateNS != nil {
			rec.CanCreateNamespaces = *canCreateNS
		}
	}
	a.users[name] = rec
	if err := a.save(); err != nil {
		return err
	}
	a.revokeUserSessionsLocked(name)
	return a.saveSessions()
}

// GrantUserNamespace sets or removes a single namespace grant for a non-admin user.
func (a *Auth) GrantUserNamespace(name, ns string, role NamespaceRole) error {
	if !validNamespaceName(ns) {
		return fmt.Errorf("invalid namespace %q", ns)
	}
	if role != "" && !ValidNamespaceRole(role) {
		return fmt.Errorf("invalid namespace role %q", role)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	rec, ok := a.users[name]
	if !ok {
		return fmt.Errorf("unknown user %q", name)
	}
	if rec.hasScope(scopeAdmin) {
		return nil
	}
	if rec.NamespaceAccess == nil {
		rec.NamespaceAccess = &NamespaceAccess{Mode: "selected", Grants: map[string]NamespaceRole{}}
	}
	if role == "" {
		delete(rec.NamespaceAccess.Grants, ns)
	} else {
		if rec.NamespaceAccess.Grants == nil {
			rec.NamespaceAccess.Grants = make(map[string]NamespaceRole)
		}
		rec.NamespaceAccess.Grants[ns] = role
	}
	a.users[name] = rec
	return a.save()
}

// UserCanAccessNamespace reports whether user may perform need (read or write)
// in ns, taking global scopes, explicit grants, namespace-wide signed-in policy,
// and public read visibility into account.
func (a *Auth) UserCanAccessNamespace(name, ns string, need Scope, isPublic bool) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.userCanAccessNamespaceLocked(name, ns, need, isPublic)
}

func (a *Auth) userCanAccessNamespaceLocked(name, ns string, need Scope, isPublic bool) bool {
	rec, ok := a.users[name]
	if !ok {
		return false
	}
	if !rec.hasScope(need) {
		return false
	}
	if rec.hasScope(scopeAdmin) {
		return true
	}
	if rec.NamespaceAccess == nil || rec.NamespaceAccess.Mode == "all" {
		return true
	}
	if role, hasGrant := rec.NamespaceAccess.Grants[ns]; hasGrant && role.Allows(need) {
		return true
	}
	if policy, ok := a.nsPolicies[ns]; ok && policy.Access == NamespaceAccessAllUsers && policy.Role.Allows(need) {
		return true
	}
	if need == scopeRead && isPublic {
		return true
	}
	return false
}

// UserCanCreateNamespace reports whether user may explicitly create a namespace.
func (a *Auth) UserCanCreateNamespace(name string) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	rec, ok := a.users[name]
	if !ok {
		return false
	}
	if rec.hasScope(scopeAdmin) {
		return true
	}
	return rec.CanCreateNamespaces && rec.hasScope(scopeWrite)
}

// UserCanManageNamespace reports whether user may read/edit/delete settings for ns.
func (a *Auth) UserCanManageNamespace(name, ns string) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	rec, ok := a.users[name]
	if !ok {
		return false
	}
	if rec.hasScope(scopeAdmin) {
		return true
	}
	policy, ok := a.nsPolicies[ns]
	return ok && policy.Owner == name && rec.hasScope(scopeWrite)
}

// UserOwnsAnyNamespace reports whether user owns at least one personal namespace.
func (a *Auth) UserOwnsAnyNamespace(name string) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.ownedNamespaceCountLocked(name) > 0
}

// UserOwnedNamespaceCount returns the number of personal namespaces owned by name.
func (a *Auth) UserOwnedNamespaceCount(name string) int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.ownedNamespaceCountLocked(name)
}

func (a *Auth) ownedNamespaceCountLocked(name string) int {
	count := 0
	for _, policy := range a.nsPolicies {
		if policy.Owner == name {
			count++
		}
	}
	return count
}

// VerifyPATForNamespace rechecks a PAT digest and its owning user against live
// expiry, scopes, and namespace permissions (used when redeeming detached
// upload capabilities).
func (a *Auth) VerifyPATForNamespace(user, digest, ns string, need Scope, isPublic bool) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	cached, ok := a.tokenCache[digest]
	if !ok || cached.user != user {
		return false
	}
	if !cached.expires.IsZero() && time.Now().After(cached.expires) {
		return false
	}
	rec, exists := a.users[user]
	if !exists {
		return false
	}
	effective := effectiveTokenScopes(rec.Scopes, cached.scopes)
	principal := tokenPrincipal{
		User:            user,
		Digest:          digest,
		Scopes:          effective,
		Namespaces:      cached.namespaces,
		NamespaceGrants: cached.namespaceGrants,
	}
	if !principal.AllowsNamespaceFor(ns, need) {
		return false
	}
	allowPublic := isPublic && !principal.Restricted()
	return a.userCanAccessNamespaceLocked(user, ns, need, allowPublic)
}
