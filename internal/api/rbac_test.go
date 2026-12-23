package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"hmd/internal/auth"
	"hmd/internal/search"
	"hmd/internal/store"
	"hmd/internal/wiki"
)

func newRBACAPI(t *testing.T) (*API, *auth.Auth) {
	t.Helper()
	st, err := store.Open(store.Options{RepoDir: t.TempDir(), Git: store.GitOptions{User: "admin"}})
	if err != nil {
		t.Fatal(err)
	}
	ix, err := search.BuildIndex(nil)
	if err != nil {
		t.Fatal(err)
	}
	authn, err := auth.Open(auth.Options{AppDir: t.TempDir(), AdminUser: "admin", AdminPass: "admin-password-long"})
	if err != nil {
		t.Fatal(err)
	}
	a := New(st, ix, authn)
	return a, authn
}

func TestNoImplicitNamespaceCreation(t *testing.T) {
	a, authn := newRBACAPI(t)
	admin := sessionCtx(t, authn, "admin")
	if _, err := a.SavePage(admin, SavePageInput{Slug: "ghost/page", Body: "body"}); CategoryOf(err) != CategoryInvalidInput {
		t.Errorf("SavePage to unknown namespace = %v, want CategoryInvalidInput", err)
	}
	if _, err := a.UploadAttachment(admin, AttachmentUploadInput{Slug: "ghost/page", Filename: "doc.txt", Content: []byte("hi")}); CategoryOf(err) != CategoryInvalidInput {
		t.Errorf("UploadAttachment to unknown namespace = %v, want CategoryInvalidInput", err)
	}
	if _, err := a.IssueUploadCapability(admin, "ghost/page", "doc.txt"); CategoryOf(err) != CategoryInvalidInput {
		t.Errorf("IssueUploadCapability for unknown namespace = %v, want CategoryInvalidInput", err)
	}
}

func TestHiddenPageMutationRequiresAdminOrPersonalOwner(t *testing.T) {
	a, authn := newRBACAPI(t)
	admin := sessionCtx(t, authn, "admin")
	if _, err := a.SaveNamespace(admin, SaveNamespaceInput{Name: "shared"}); err != nil {
		t.Fatal(err)
	}
	if err := authn.AddUserWithPolicy("alice", "alice-password-long", []string{"read", "write"}, true, map[string]auth.NamespaceRole{
		"shared": auth.NamespaceRoleWrite,
	}); err != nil {
		t.Fatal(err)
	}
	alice := sessionCtx(t, authn, "alice")
	// Non-admin writer on a shared namespace cannot write hidden template pages.
	if _, err := a.SavePage(alice, SavePageInput{Slug: "shared/template", Body: "hi", Hidden: true}); CategoryOf(err) != CategoryForbidden {
		t.Errorf("non-admin hidden save on shared namespace = %v, want forbidden", err)
	}
	// Admin can write hidden pages.
	if _, err := a.SavePage(admin, SavePageInput{Slug: "shared/template", Body: "admin", Hidden: true}); err != nil {
		t.Fatalf("admin hidden save = %v", err)
	}
	// Non-admin cannot delete admin-owned hidden page.
	if _, err := a.DeletePage(alice, "shared/template", true, ""); CategoryOf(err) != CategoryForbidden {
		t.Errorf("non-admin hidden delete on shared namespace = %v, want forbidden", err)
	}
	// Alice creates a personal namespace; her browser session can edit its hidden template.
	if _, err := a.SaveNamespace(alice, SaveNamespaceInput{Name: "alice-notes"}); err != nil {
		t.Fatalf("alice SaveNamespace = %v", err)
	}
	if _, err := a.SavePage(alice, SavePageInput{Slug: "alice-notes/template", Body: "mine", Hidden: true}); err != nil {
		t.Fatalf("owner hidden save = %v", err)
	}
	// Even for her personal namespace, a bearer token cannot mutate hidden pages.
	alicePAT := auth.WithTokenPrincipal(context.Background(), auth.TokenPrincipal{User: "alice", Scopes: []string{"read", "write"}})
	if _, err := a.SavePage(alicePAT, SavePageInput{Slug: "alice-notes/other", Body: "pat", Hidden: true}); CategoryOf(err) != CategoryForbidden {
		t.Errorf("owner PAT hidden save = %v, want forbidden", err)
	}
}

func TestPageDiffBlocksCrossNamespacePreMoveHistory(t *testing.T) {
	a, authn := newRBACAPI(t)
	admin := sessionCtx(t, authn, "admin")
	for _, ns := range []string{"secret", "notes"} {
		if _, err := a.SaveNamespace(admin, SaveNamespaceInput{Name: ns}); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := a.SavePage(admin, SavePageInput{Slug: "secret/doc", Title: "Doc", Body: "TOP SECRET CONTENT"})
	if err != nil {
		t.Fatal(err)
	}
	secretHist, err := a.PageHistory(admin, "secret/doc")
	if err != nil || len(secretHist) == 0 {
		t.Fatalf("secret history = %+v, %v", secretHist, err)
	}
	secretCommit := secretHist[0].Hash
	// Move the page into notes and scrub the secret in a follow-up edit.
	if _, err := a.MovePage(admin, MovePageInput{FromSlug: "secret/doc", ToSlug: "notes/doc", BaseHash: saved.BlobHash}); err != nil {
		t.Fatal(err)
	}
	view, err := a.ViewPage(admin, "notes/doc")
	if err != nil {
		t.Fatal(err)
	}
	cleanBody := "public safe content"
	if _, err := a.UpdatePage(admin, UpdatePageInput{Slug: "notes/doc", BaseHash: view.Hash, Body: &cleanBody}); err != nil {
		t.Fatal(err)
	}
	notesHist, err := a.PageHistory(admin, "notes/doc")
	if err != nil || len(notesHist) == 0 {
		t.Fatalf("notes history = %+v, %v", notesHist, err)
	}
	if err := authn.AddUserWithPolicy("alice", "alice-password-long", []string{"read"}, false, map[string]auth.NamespaceRole{
		"notes": auth.NamespaceRoleRead,
	}); err != nil {
		t.Fatal(err)
	}
	alice := sessionCtx(t, authn, "alice")
	// Alice must not be able to diff notes/doc against a commit from secret/.
	if diff, err := a.PageDiff(alice, "notes/doc", secretCommit, notesHist[0].Hash); err == nil || strings.Contains(diff, "TOP SECRET") {
		t.Fatalf("cross-namespace PageDiff = (%q, %v), want error without secret", diff, err)
	}
	// Invalid slug must also be rejected.
	if _, err := a.PageDiff(alice, "../secret/doc", secretCommit, notesHist[0].Hash); CategoryOf(err) != CategoryInvalidInput {
		t.Fatalf("invalid slug PageDiff = %v, want invalid input", err)
	}
}

func TestPATAndSessionUploadCapabilityRecheckedAtRedemption(t *testing.T) {
	a, authn := newRBACAPI(t)
	admin := sessionCtx(t, authn, "admin")
	if _, err := a.SaveNamespace(admin, SaveNamespaceInput{Name: "notes"}); err != nil {
		t.Fatal(err)
	}
	if err := authn.AddUserWithPolicy("alice", "alice-password-long", []string{"read", "write"}, false, map[string]auth.NamespaceRole{
		"notes": auth.NamespaceRoleWrite,
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := authn.AddTokenWithGrants("alice", "uploader", time.Time{}, []string{"read", "write"}, []string{"notes"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	principal, ok := authn.UserForBearer(raw)
	if !ok {
		t.Fatal("UserForBearer failed")
	}
	patCtx := auth.WithTokenPrincipal(context.Background(), principal)
	patCap, err := a.IssueUploadCapability(patCtx, "notes/page", "file.txt")
	if err != nil {
		t.Fatal(err)
	}
	// Revoke PAT before redemption.
	if err := authn.RemoveToken("alice", "uploader"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RedeemUploadCapability(context.Background(), patCap.Token, "file.txt", []byte("payload")); CategoryOf(err) != CategoryNotFound {
		t.Fatalf("revoked PAT upload capability redeemed: %v", err)
	}

	// Session-issued capability is also rechecked if user loses namespace write permission.
	sessCap, err := a.IssueUploadCapability(sessionCtx(t, authn, "alice"), "notes/page", "file2.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := authn.GrantUserNamespace("alice", "notes", auth.NamespaceRoleRead); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RedeemUploadCapability(context.Background(), sessCap.Token, "file2.txt", []byte("payload")); CategoryOf(err) != CategoryNotFound {
		t.Fatalf("downgraded session upload capability redeemed: %v", err)
	}
}

func TestDisjointUsersIsolatedAndTagOracleClosed(t *testing.T) {
	a, authn := newRBACAPI(t)
	admin := sessionCtx(t, authn, "admin")
	for _, ns := range []string{"notes", "work"} {
		if _, err := a.SaveNamespace(admin, SaveNamespaceInput{Name: ns}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.SavePage(admin, SavePageInput{Slug: "notes/plan", Title: "Alice Plan", Tags: []string{"AlphaTag"}, Body: "alpha unique content"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SavePage(admin, SavePageInput{Slug: "work/roadmap", Title: "Secret Roadmap", Tags: []string{"TopSecretTag"}, Body: "omega secret content [[notes/plan]]"}); err != nil {
		t.Fatal(err)
	}
	if err := authn.AddUserWithPolicy("alice", "alice-password-long", []string{"read", "write"}, false, map[string]auth.NamespaceRole{
		"notes": auth.NamespaceRoleWrite,
	}); err != nil {
		t.Fatal(err)
	}
	alice := sessionCtx(t, authn, "alice")

	pages, err := a.ListPages(alice)
	if err != nil || len(pages) != 1 || pages[0].Slug != "notes/plan" {
		t.Errorf("alice ListPages = %+v, %v", pages, err)
	}
	if _, err := a.ViewPage(alice, "work/roadmap"); CategoryOf(err) != CategoryForbidden {
		t.Errorf("alice ViewPage(work/roadmap) = %v, want forbidden", err)
	}
	hits, err := a.SearchPages(alice, "omega")
	if err != nil || len(hits) != 0 {
		t.Errorf("alice SearchPages(omega) = %+v, %v", hits, err)
	}
	backlinks, err := a.Backlinks(alice, "notes/plan")
	if err != nil || len(backlinks) != 0 {
		t.Errorf("alice Backlinks leaked work/roadmap: %+v", backlinks)
	}
	// TagPages must not reveal canonical capitalisation "TopSecretTag" when 0 pages are visible.
	tagName, tagPages := a.TagPages(alice, "topsecrettag")
	if tagName != "topsecrettag" || len(tagPages) != 0 {
		t.Errorf("TagPages leaked canonical tag name: (%q, %+v)", tagName, tagPages)
	}
	// CreateToken must not act as an existence oracle for forbidden vs nonexistent namespaces.
	alicePAT := auth.WithTokenPrincipal(context.Background(), auth.TokenPrincipal{User: "alice", Scopes: []string{"read", "preferences"}, Namespaces: []string{"notes"}})
	_, errExisting := a.CreateToken(alicePAT, "t1", time.Time{}, []string{"read"}, []string{"work"})
	_, errMissing := a.CreateToken(alicePAT, "t2", time.Time{}, []string{"read"}, []string{"does-not-exist"})
	if CategoryOf(errExisting) != CategoryForbidden || CategoryOf(errMissing) != CategoryForbidden {
		t.Errorf("CreateToken oracle: existing=%v missing=%v, want both forbidden", errExisting, errMissing)
	}
}

func TestPersonalNamespaceRestrictionsAndPerNamespacePATRoles(t *testing.T) {
	a, authn := newRBACAPI(t)
	admin := sessionCtx(t, authn, "admin")
	if err := authn.AddUserWithPolicy("alice", "alice-password-long", []string{"read", "write"}, true, nil); err != nil {
		t.Fatal(err)
	}
	if err := authn.AddUserWithPolicy("bob", "bob-password-long", []string{"read", "write"}, false, nil); err != nil {
		t.Fatal(err)
	}
	alice := sessionCtx(t, authn, "alice")
	bob := sessionCtx(t, authn, "bob")

	// Alice cannot make her personal namespace public or configure static export.
	if _, err := a.SaveNamespace(alice, SaveNamespaceInput{Name: "alice-pub", Config: wiki.NamespaceConfig{Public: true}}); CategoryOf(err) != CategoryForbidden {
		t.Errorf("non-admin public namespace = %v, want forbidden", err)
	}
	if _, err := a.SaveNamespace(alice, SaveNamespaceInput{Name: "alice-exp", Config: wiki.NamespaceConfig{Export: wiki.ExportConfig{BaseURL: "https://example.org/"}}}); CategoryOf(err) != CategoryForbidden {
		t.Errorf("non-admin export namespace = %v, want forbidden", err)
	}
	// Alice creates a private personal namespace explicitly.
	if _, err := a.SaveNamespace(alice, SaveNamespaceInput{Name: "alice-space", Config: wiki.NamespaceConfig{Description: "My space"}}); err != nil {
		t.Fatalf("alice personal namespace create = %v", err)
	}
	if _, err := a.SavePage(alice, SavePageInput{Slug: "alice-space/note", Body: "hello"}); err != nil {
		t.Fatalf("alice save in personal namespace = %v", err)
	}
	// Bob cannot read or manage Alice's personal namespace.
	if _, err := a.ViewPage(bob, "alice-space/note"); CategoryOf(err) != CategoryForbidden {
		t.Errorf("bob read alice-space = %v, want forbidden", err)
	}
	// Admin can create an all_users namespace with read role and grant Alice write.
	allUsersRead := &auth.NamespacePolicy{Access: auth.NamespaceAccessAllUsers, Role: auth.NamespaceRoleRead}
	if _, err := a.SaveNamespace(admin, SaveNamespaceInput{
		Name:   "handbook",
		Policy: allUsersRead,
	}); err != nil {
		t.Fatalf("admin SaveNamespace(all_users) = %v", err)
	}
	if _, err := a.SavePage(admin, SavePageInput{Slug: "handbook/start", Body: "welcome"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ViewPage(bob, "handbook/start"); err != nil {
		t.Errorf("bob read all_users namespace = %v, want nil", err)
	}
	if _, err := a.SavePage(bob, SavePageInput{Slug: "handbook/edit", Body: "nope"}); CategoryOf(err) != CategoryForbidden {
		t.Errorf("bob write all_users read-only namespace = %v, want forbidden", err)
	}

	// Alice mints a PAT with write on alice-space and read-only on handbook.
	raw, err := a.CreateTokenWithGrants(alice, "mixed", time.Time{}, []string{"read", "write"}, nil, map[string]auth.NamespaceRole{
		"alice-space": auth.NamespaceRoleWrite,
		"handbook":    auth.NamespaceRoleRead,
	})
	if err != nil {
		t.Fatalf("CreateTokenWithGrants = %v", err)
	}
	principal, ok := authn.UserForBearer(raw)
	if !ok {
		t.Fatal("UserForBearer failed")
	}
	mixedCtx := auth.WithTokenPrincipal(context.Background(), principal)
	if _, err := a.ViewPage(mixedCtx, "handbook/start"); err != nil {
		t.Errorf("mixed PAT read handbook = %v", err)
	}
	if _, err := a.SavePage(mixedCtx, SavePageInput{Slug: "handbook/new", Body: "x"}); CategoryOf(err) != CategoryForbidden {
		t.Errorf("mixed PAT write handbook = %v, want forbidden", err)
	}
	if _, err := a.SavePage(mixedCtx, SavePageInput{Slug: "alice-space/from-pat", Body: "ok"}); err != nil {
		t.Errorf("mixed PAT write alice-space = %v", err)
	}
}

func TestOwnerCanShareReadOnlyAndKeepsAdminSettings(t *testing.T) {
	a, authn := newRBACAPI(t)
	admin := sessionCtx(t, authn, "admin")
	for _, u := range []string{"alice", "bob", "carol"} {
		if err := authn.AddUserWithPolicy(u, u+"-password-long", []string{"read", "write"}, u == "alice", nil); err != nil {
			t.Fatal(err)
		}
	}
	alice := sessionCtx(t, authn, "alice")
	bob := sessionCtx(t, authn, "bob")
	save := func(ctx context.Context, cfg wiki.NamespaceConfig, policy *auth.NamespacePolicy) (*NamespaceDetail, error) {
		t.Helper()
		var hash string
		if _, ok := a.Namespaces()["desk"]; ok {
			detail, err := a.ReadNamespace(admin, "desk")
			if err != nil {
				t.Fatal(err)
			}
			hash = detail.Hash
		}
		return a.SaveNamespace(ctx, SaveNamespaceInput{Name: "desk", Config: cfg, Policy: policy, BaseHash: hash})
	}
	everyone := func(role auth.NamespaceRole) *auth.NamespacePolicy {
		return &auth.NamespacePolicy{Access: auth.NamespaceAccessAllUsers, Role: role}
	}

	if _, err := save(alice, wiki.NamespaceConfig{}, everyone(auth.NamespaceRoleRead)); err != nil {
		t.Fatalf("owner create shared = %v", err)
	}
	if _, err := a.SavePage(alice, SavePageInput{Slug: "desk/note", Body: "hi"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ViewPage(bob, "desk/note"); err != nil {
		t.Errorf("bob read shared namespace = %v", err)
	}
	if _, err := a.SavePage(bob, SavePageInput{Slug: "desk/bob", Body: "no"}); CategoryOf(err) != CategoryForbidden {
		t.Errorf("bob write = %v, want forbidden", err)
	}
	if _, err := save(alice, wiki.NamespaceConfig{}, everyone(auth.NamespaceRoleWrite)); CategoryOf(err) != CategoryForbidden {
		t.Errorf("owner share for writing = %v, want forbidden", err)
	}

	// An admin's individual grant and publishing settings survive the owner's save.
	published := wiki.NamespaceConfig{Public: true, Title: "Desk", Export: wiki.ExportConfig{BaseURL: "https://example.org/"}}
	if _, err := save(admin, published, nil); err != nil {
		t.Fatal(err)
	}
	if err := authn.GrantUserNamespace("carol", "desk", auth.NamespaceRoleWrite); err != nil {
		t.Fatal(err)
	}
	detail, err := save(alice, wiki.NamespaceConfig{Description: "mine"}, &auth.NamespacePolicy{Access: auth.NamespaceAccessSpecific})
	if err != nil {
		t.Fatalf("owner make private = %v", err)
	}
	if !detail.Config.Public || detail.Config.Title != "Desk" || detail.Config.Export.BaseURL == "" {
		t.Errorf("owner save lost admin settings: %+v", detail.Config)
	}
	if len(detail.UserGrants) != 0 {
		t.Errorf("owner can see other users' grants: %v", detail.UserGrants)
	}
	if got := authn.NamespaceUserGrants("desk")["carol"]; got != auth.NamespaceRoleWrite {
		t.Errorf("carol grant = %q, want write", got)
	}
}

func TestAdminCanAdoptPersonalNamespace(t *testing.T) {
	a, authn := newRBACAPI(t)
	admin := sessionCtx(t, authn, "admin")
	if err := authn.AddUserWithPolicy("alice", "alice-password-long", []string{"read", "write"}, true, nil); err != nil {
		t.Fatal(err)
	}
	alice := sessionCtx(t, authn, "alice")
	if _, err := a.SaveNamespace(alice, SaveNamespaceInput{Name: "desk"}); err != nil {
		t.Fatal(err)
	}
	if err := a.AdoptNamespace(alice, "desk"); CategoryOf(err) != CategoryForbidden {
		t.Errorf("owner adopt = %v, want forbidden", err)
	}
	if err := a.AdoptNamespace(admin, "desk"); err != nil {
		t.Fatalf("admin adopt = %v", err)
	}
	if owner := authn.NamespacePolicy("desk").Owner; owner != "" {
		t.Errorf("owner = %q, want none", owner)
	}
	if authn.UserCanManageNamespace("alice", "desk") || authn.UserOwnedNamespaceCount("alice") != 0 {
		t.Error("former owner still manages or counts the namespace")
	}
	if _, err := a.SavePage(alice, SavePageInput{Slug: "desk/note", Body: "still mine to edit"}); err != nil {
		t.Errorf("former owner write = %v, want nil", err)
	}
	if err := a.AdoptNamespace(admin, "desk"); CategoryOf(err) != CategoryInvalidInput {
		t.Errorf("adopt without owner = %v, want invalid input", err)
	}
}

// TestNewNamespaceIgnoresOldAccess covers a namespace removed through Git,
// which leaves its policy and grants behind.
func TestNewNamespaceIgnoresOldAccess(t *testing.T) {
	for _, creator := range []string{"alice", "admin"} {
		t.Run(creator, func(t *testing.T) {
			a, authn := newRBACAPI(t)
			for _, name := range []string{"alice", "bob", "carol"} {
				if err := authn.AddUserWithPolicy(name, name+"-password-long", []string{"read", "write"}, true, nil); err != nil {
					t.Fatal(err)
				}
			}
			if err := authn.RegisterPersonalNamespace("carol", "desk"); err != nil {
				t.Fatal(err)
			}
			if err := authn.GrantUserNamespace("bob", "desk", auth.NamespaceRoleWrite); err != nil {
				t.Fatal(err)
			}
			ctx := sessionCtx(t, authn, creator)
			if _, err := a.SaveNamespace(ctx, SaveNamespaceInput{Name: "desk"}); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"bob", "carol"} {
				if a.CanReadNamespace(sessionCtx(t, authn, name), "desk") {
					t.Errorf("%s kept access from the old namespace", name)
				}
			}
			if authn.UserCanManageNamespace("carol", "desk") {
				t.Error("the old owner manages the new namespace")
			}
			if !a.CanWriteNamespace(ctx, "desk") {
				t.Error("the creator cannot write to the new namespace")
			}
		})
	}
}

// TestTokenLimitedToPublicNamespaceCanReadIt covers a user whose only access to
// a namespace is that it is public.
func TestTokenLimitedToPublicNamespaceCanReadIt(t *testing.T) {
	a, authn := newRBACAPI(t)
	admin := sessionCtx(t, authn, "admin")
	for _, name := range []string{"handbook", "news"} {
		if _, err := a.SaveNamespace(admin, SaveNamespaceInput{Name: name, Config: wiki.NamespaceConfig{Public: true}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := authn.AddUserWithPolicy("alice", "alice-password-long", []string{"read", "write"}, false, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := a.CreateToken(sessionCtx(t, authn, "alice"), "handbook only", time.Time{}, []string{"read", "write"}, []string{"handbook"})
	if err != nil {
		t.Fatal(err)
	}
	principal, ok := authn.UserForBearer(raw)
	if !ok {
		t.Fatal("token not accepted")
	}
	token := auth.WithTokenPrincipal(t.Context(), principal)
	if !a.CanReadNamespace(token, "handbook") {
		t.Error("token cannot read the public namespace it was created for")
	}
	if a.CanWriteNamespace(token, "handbook") {
		t.Error("public access let the token write")
	}
	if a.CanReadNamespace(token, "news") {
		t.Error("token reads a public namespace outside its list")
	}
	if !authn.VerifyPATForNamespace("alice", principal.Digest, "handbook", ScopeRead, true) {
		t.Error("VerifyPATForNamespace disagrees with CanReadNamespace")
	}
}

func TestRenameLeavesLinksInUnwritablePages(t *testing.T) {
	a, authn := newRBACAPI(t)
	admin := sessionCtx(t, authn, "admin")
	for _, name := range []string{"team", "shared", "secret"} {
		if _, err := a.SaveNamespace(admin, SaveNamespaceInput{Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	if err := authn.AddUserWithPolicy("bob", "bob-password-long", []string{"read", "write"}, false, map[string]auth.NamespaceRole{
		"team": auth.NamespaceRoleWrite, "shared": auth.NamespaceRoleRead,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SavePage(admin, SavePageInput{Slug: "team/plan", Title: "Team Plan", Body: "plan"}); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"team/index", "shared/links", "secret/links"} {
		if _, err := a.SavePage(admin, SavePageInput{Slug: slug, Title: slug, Body: "See [[Team Plan]]"}); err != nil {
			t.Fatal(err)
		}
	}
	result, err := a.RenamePage(sessionCtx(t, authn, "bob"), RenamePageInput{Slug: "team/plan", NewTitle: "Team Roadmap"})
	if err != nil {
		t.Fatalf("rename = %v, want nil", err)
	}
	if len(result.FailedLinks) != 1 || result.FailedLinks[0] != "shared/links" {
		t.Errorf("FailedLinks = %v, want only the readable shared/links", result.FailedLinks)
	}
	for slug, want := range map[string]string{
		"team/index": "[[Team Roadmap]]", "shared/links": "[[Team Plan]]", "secret/links": "[[Team Plan]]",
	} {
		view, err := a.ViewPage(admin, slug)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(view.Body, want) {
			t.Errorf("%s = %q, want it to contain %s", slug, view.Body, want)
		}
	}
}
