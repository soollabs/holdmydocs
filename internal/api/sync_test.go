package api

import (
	"slices"
	"testing"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"

	"hmd/internal/auth"
	"hmd/internal/config"
	"hmd/internal/search"
	"hmd/internal/store"
)

// TestSyncHidesCommitsFromPrivateNamespaces pins that a sync only reports
// commits whose files the caller may read.
func TestSyncHidesCommitsFromPrivateNamespaces(t *testing.T) {
	remote := t.TempDir()
	if _, err := git.PlainInitWithOptions(remote, &git.PlainInitOptions{Bare: true, DefaultBranch: plumbing.Main}); err != nil {
		t.Fatal(err)
	}
	open := func() *store.Store {
		t.Helper()
		s, err := store.Open(store.Options{RepoDir: t.TempDir(), Git: store.GitOptions{User: "sync", RemoteURL: remote}})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	upstream := open()
	push := func(paths ...string) {
		t.Helper()
		for _, path := range paths {
			if _, err := upstream.Save(path, []byte("body"), "Update "+path, "editor", "editor@example.org"); err != nil {
				t.Fatal(err)
			}
		}
		if state, detail := upstream.PushNow(); state != "ok" {
			t.Fatalf("push = %s: %s", state, detail)
		}
	}
	push("team/start.md")

	authn, err := auth.Open(auth.Options{AppDir: t.TempDir(), AdminUser: "admin", AdminPass: "admin-password-long"})
	if err != nil {
		t.Fatal(err)
	}
	if err := authn.AddUserWithPolicy("bob", "bob-password-long", []string{"read"}, false, map[string]auth.NamespaceRole{
		"team": auth.NamespaceRoleRead,
	}); err != nil {
		t.Fatal(err)
	}
	index, err := search.BuildIndex(nil)
	if err != nil {
		t.Fatal(err)
	}
	bobStore, adminStore := open(), open()
	push("team/plan.md", "secret/merger.md")
	for _, tc := range []struct {
		user  string
		store *store.Store
		want  []string
	}{
		{"bob", bobStore, []string{"Update team/plan.md"}},
		{"admin", adminStore, []string{"Update secret/merger.md", "Update team/plan.md"}},
	} {
		a := New(tc.store, index, authn)
		a.SetConfig(config.Config{SyncMode: "bidirectional", Git: config.GitConfig{RemoteURL: remote}})
		status, err := a.Sync(sessionCtx(t, authn, tc.user))
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, commit := range status.Commits {
			got = append(got, commit.Message)
		}
		slices.Sort(got)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s sees commits %q, want %q", tc.user, got, tc.want)
		}
	}
}
