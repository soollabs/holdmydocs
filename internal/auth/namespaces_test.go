package auth

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMigrateNamespaceAccessSnapshotsLegacyUsersOnly(t *testing.T) {
	appDir := t.TempDir()
	a, err := Open(Options{AppDir: appDir, AdminUser: "admin", AdminPass: "admin-password-long"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.AddUserWithScopes("reader", "reader-password-long", []string{"read"}); err != nil {
		t.Fatal(err)
	}
	if err := a.AddUserWithScopes("writer", "writer-password-long", []string{"read", "write"}); err != nil {
		t.Fatal(err)
	}
	// Simulate an upgraded users.json from before per-user namespace access existed:
	// legacy users have a nil NamespaceAccess field on disk.
	usersPath := filepath.Join(appDir, "users.json")
	raw, err := os.ReadFile(usersPath)
	if err != nil {
		t.Fatal(err)
	}
	var disk map[string]map[string]any
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatal(err)
	}
	delete(disk["reader"], "namespace_access")
	delete(disk["writer"], "namespace_access")
	patched, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(usersPath, patched, 0o600); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(Options{AppDir: appDir})
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.MigrateNamespaceAccess([]string{"notes", "work"}); err != nil {
		t.Fatal(err)
	}

	// Legacy users keep access to namespaces that already existed at upgrade time.
	if !reopened.UserCanAccessNamespace("reader", "notes", ScopeRead, false) {
		t.Error("migrated reader lost read access to pre-existing namespace notes")
	}
	if reopened.UserCanAccessNamespace("reader", "notes", ScopeWrite, false) {
		t.Error("migrated reader gained write access to notes")
	}
	if !reopened.UserCanAccessNamespace("writer", "work", ScopeWrite, false) {
		t.Error("migrated writer lost write access to pre-existing namespace work")
	}
	// A namespace created after upgrade stays private to admins unless granted.
	if reopened.UserCanAccessNamespace("writer", "secret", ScopeRead, false) {
		t.Error("migrated writer can access namespace created after upgrade")
	}
	// A newly created user starts with zero private namespaces.
	if err := reopened.AddUserWithScopes("fresh", "fresh-password-long", []string{"read", "write"}); err != nil {
		t.Fatal(err)
	}
	if reopened.UserCanAccessNamespace("fresh", "notes", ScopeRead, false) {
		t.Error("newly created user unexpectedly has access to private namespace notes")
	}
	// Running migration again does not widen the fresh user's access.
	if err := reopened.MigrateNamespaceAccess([]string{"notes", "work", "secret"}); err != nil {
		t.Fatal(err)
	}
	if reopened.UserCanAccessNamespace("fresh", "notes", ScopeRead, false) {
		t.Error("re-running migration widened access for already-initialised user")
	}
}

func TestUserCanAccessNamespaceMatrix(t *testing.T) {
	a, err := Open(Options{AppDir: t.TempDir(), AdminUser: "admin", AdminPass: "admin-password-long"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.AddUserWithPolicy("reader", "reader-password-long", []string{"read"}, false, map[string]NamespaceRole{
		"notes": NamespaceRoleWrite, // capped by global read-only scope
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.AddUserWithPolicy("writer", "writer-password-long", []string{"read", "write"}, false, map[string]NamespaceRole{
		"notes": NamespaceRoleRead,
		"work":  NamespaceRoleWrite,
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.SetNamespacePolicy("shared-read", NamespacePolicy{Access: NamespaceAccessAllUsers, Role: NamespaceRoleRead}, nil); err != nil {
		t.Fatal(err)
	}
	if err := a.SetNamespacePolicy("shared-write", NamespacePolicy{Access: NamespaceAccessAllUsers, Role: NamespaceRoleWrite}, nil); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name     string
		user, ns string
		need     Scope
		isPublic bool
		want     bool
	}{
		{"admin reads any", "admin", "secret", ScopeRead, false, true},
		{"admin writes any", "admin", "secret", ScopeWrite, false, true},
		{"reader write grant capped by global read", "reader", "notes", ScopeWrite, false, false},
		{"reader reads granted", "reader", "notes", ScopeRead, false, true},
		{"reader denied ungranted specific", "reader", "work", ScopeRead, false, false},
		{"writer reads read-grant", "writer", "notes", ScopeRead, false, true},
		{"writer denied write on read-grant", "writer", "notes", ScopeWrite, false, false},
		{"writer writes write-grant", "writer", "work", ScopeWrite, false, true},
		{"all_users read allows reader read", "reader", "shared-read", ScopeRead, false, true},
		{"all_users read blocks writer write", "writer", "shared-read", ScopeWrite, false, false},
		{"all_users write allows writer write", "writer", "shared-write", ScopeWrite, false, true},
		{"all_users write capped for reader", "reader", "shared-write", ScopeWrite, false, false},
		{"public allows signed-in read", "reader", "pub", ScopeRead, true, true},
		{"public never grants write", "writer", "pub", ScopeWrite, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := a.UserCanAccessNamespace(tc.user, tc.ns, tc.need, tc.isPublic); got != tc.want {
				t.Errorf("UserCanAccessNamespace(%q, %q, %q, public=%v) = %v, want %v", tc.user, tc.ns, tc.need, tc.isPublic, got, tc.want)
			}
		})
	}
}

func TestPersonalNamespaceLifecycleAndCap(t *testing.T) {
	appDir := t.TempDir()
	a, err := Open(Options{AppDir: appDir, AdminUser: "admin", AdminPass: "admin-password-long"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.AddUserWithPolicy("alice", "alice-password-long", []string{"read", "write"}, true, nil); err != nil {
		t.Fatal(err)
	}
	if err := a.AddUserWithPolicy("readonly", "readonly-password-long", []string{"read"}, true, nil); err != nil {
		t.Fatal(err)
	}
	if !a.UserCanCreateNamespace("alice") {
		t.Fatal("alice should be allowed to create personal namespaces")
	}
	if a.UserCanCreateNamespace("readonly") {
		t.Fatal("read-only user must not be allowed to create personal namespaces")
	}
	for i := range MaxPersonalNamespacesPerUser {
		ns := "alice-ns-" + string(rune('a'+i))
		if err := a.RegisterPersonalNamespace("alice", ns); err != nil {
			t.Fatalf("RegisterPersonalNamespace(%q): %v", ns, err)
		}
	}
	if err := a.RegisterPersonalNamespace("alice", "alice-ns-overflow"); !errors.Is(err, ErrPersonalNamespaceLimit) {
		t.Fatalf("overflow RegisterPersonalNamespace = %v, want ErrPersonalNamespaceLimit", err)
	}
	if !a.UserCanManageNamespace("alice", "alice-ns-a") {
		t.Error("alice should manage her personal namespace")
	}
	if !a.UserCanAccessNamespace("alice", "alice-ns-a", ScopeWrite, false) {
		t.Error("alice should have write access to her personal namespace")
	}
	// Reload from disk and verify namespaces.json survived with 0600 permissions.
	info, err := os.Stat(filepath.Join(appDir, "namespaces.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("namespaces.json mode = %o, want 0600", info.Mode().Perm())
	}
	reloaded, err := Open(Options{AppDir: appDir})
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.NamespacePolicy("alice-ns-a").Owner != "alice" {
		t.Errorf("reloaded owner = %q, want alice", reloaded.NamespacePolicy("alice-ns-a").Owner)
	}
	// Deleting the owning user clears ownership rather than letting a recreated account inherit it.
	if err := reloaded.DeleteUser("alice"); err != nil {
		t.Fatal(err)
	}
	if reloaded.NamespacePolicy("alice-ns-a").Owner != "" {
		t.Errorf("owner after user deletion = %q, want empty", reloaded.NamespacePolicy("alice-ns-a").Owner)
	}
}

func TestPATPerNamespaceGrantsAndAdminClearsNamespaces(t *testing.T) {
	a, err := Open(Options{AppDir: t.TempDir(), AdminUser: "admin", AdminPass: "admin-password-long"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.AddUserWithPolicy("alice", "alice-password-long", []string{"read", "write"}, false, map[string]NamespaceRole{
		"notes": NamespaceRoleWrite,
		"work":  NamespaceRoleWrite,
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := a.AddTokenWithGrants("alice", "scoped", time.Time{}, []string{"read", "write"}, nil, map[string]NamespaceRole{
		"notes": NamespaceRoleRead,
		"work":  NamespaceRoleWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	principal, ok := a.UserForBearer(raw)
	if !ok {
		t.Fatal("VerifyToken failed")
	}
	if !principal.AllowsNamespaceFor("notes", ScopeRead) || principal.AllowsNamespaceFor("notes", ScopeWrite) {
		t.Errorf("notes role = %+v, want read-only", principal.NamespaceGrants)
	}
	if !principal.AllowsNamespaceFor("work", ScopeWrite) || principal.AllowsNamespaceFor("secret", ScopeRead) {
		t.Errorf("work/secret grants = %+v", principal.NamespaceGrants)
	}
	if !a.VerifyPATForNamespace("alice", principal.Digest, "work", ScopeWrite, false) {
		t.Error("VerifyPATForNamespace rejected valid write namespace")
	}
	if a.VerifyPATForNamespace("alice", principal.Digest, "notes", ScopeWrite, false) {
		t.Error("VerifyPATForNamespace allowed write on read-only PAT namespace")
	}
	// Revoking the user's namespace grant invalidates live PAT verification immediately.
	if err := a.SetUserPolicy("alice", []string{"read", "write"}, nil, map[string]NamespaceRole{"notes": NamespaceRoleRead}); err != nil {
		t.Fatal(err)
	}
	if a.VerifyPATForNamespace("alice", principal.Digest, "work", ScopeWrite, false) {
		t.Error("VerifyPATForNamespace succeeded after user's namespace grant was removed")
	}
	// Admin PAT drops any supplied namespace restriction (matching OAuth).
	adminRaw, err := a.AddTokenWithGrants("admin", "admin-tok", time.Time{}, []string{"admin"}, []string{"notes"}, map[string]NamespaceRole{"notes": NamespaceRoleRead})
	if err != nil {
		t.Fatal(err)
	}
	adminPrincipal, ok := a.UserForBearer(adminRaw)
	if !ok {
		t.Fatal("VerifyToken(admin) failed")
	}
	if len(adminPrincipal.Namespaces) != 0 || len(adminPrincipal.NamespaceGrants) != 0 {
		t.Errorf("admin PAT kept namespace restrictions: namespaces=%v grants=%v", adminPrincipal.Namespaces, adminPrincipal.NamespaceGrants)
	}
}
