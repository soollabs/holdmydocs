package api

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hmd/internal/auth"
	"hmd/internal/config"
	"hmd/internal/search"
	"hmd/internal/store"
	"hmd/internal/wiki"
)

func newMutationAPI(t *testing.T, ix *search.Index) (*API, *store.Store) {
	t.Helper()
	st, err := store.Open(store.Options{RepoDir: t.TempDir(), Git: store.GitOptions{User: "tester"}})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	a := New(st, ix, nil)
	a.SetConfig(config.Config{Git: config.GitConfig{Author: "Tester <tester@hmd.local>"}})
	a.SetNamespaces(wiki.NamespaceRegistry{"notes": {}})
	return a, st
}

func writeCtx() context.Context {
	return auth.WithTokenPrincipal(context.Background(), auth.TokenPrincipal{User: "tester", Scopes: []string{"write", "read"}})
}

// TestSavePageCommitSucceedsWhenIndexFails separates a committed write from a
// derived-index failure: the page is durable, the operation is a success, and
// the failure surfaces only as an index warning.
func TestSavePageCommitSucceedsWhenIndexFails(t *testing.T) {
	ix, err := search.BuildIndex(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ix.Close(); err != nil {
		t.Fatal(err)
	}
	a, st := newMutationAPI(t, ix)

	mutation, err := a.SavePage(writeCtx(), SavePageInput{Slug: "notes/page", Title: "Page", Body: "body"})
	if err != nil {
		t.Fatalf("SavePage after index failure = %v, want a committed success", err)
	}
	if mutation.Slug != "notes/page" || mutation.BlobHash == "" {
		t.Fatalf("mutation = %+v, want committed slug and hash", mutation)
	}
	if mutation.IndexWarning == "" {
		t.Fatal("mutation has no index warning after an index failure")
	}
	content, _, err := st.Read(wiki.PageFile("notes/page"))
	if err != nil {
		t.Fatalf("reading committed page: %v", err)
	}
	if !strings.Contains(string(content), "body") {
		t.Fatalf("committed content = %q, want the written body", content)
	}
}

// TestSavePagePreCommitConflictDoesNotCommit checks a rejected optimistic write
// leaves the committed revision untouched.
func TestSavePagePreCommitConflictDoesNotCommit(t *testing.T) {
	ix, err := search.BuildIndex(nil)
	if err != nil {
		t.Fatal(err)
	}
	a, st := newMutationAPI(t, ix)
	ctx := writeCtx()
	if _, err := a.SavePage(ctx, SavePageInput{Slug: "notes/page", Title: "Page", Body: "first"}); err != nil {
		t.Fatal(err)
	}
	_, err = a.SavePage(ctx, SavePageInput{Slug: "notes/page", Title: "Page", Body: "second"})
	if err == nil || CategoryOf(err) != CategoryConflict {
		t.Fatalf("create over an existing page = %v, want a conflict", err)
	}
	content, _, err := st.Read(wiki.PageFile("notes/page"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "first") {
		t.Fatalf("content changed after a rejected write: %q", content)
	}
}

// TestUpdatePagePatchesOmittedMetadata verifies patch semantics: an omitted
// metadata field keeps its on-disk value.
func TestUpdatePagePatchesOmittedMetadata(t *testing.T) {
	ix, err := search.BuildIndex(nil)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := newMutationAPI(t, ix)
	ctx := writeCtx()
	created, err := a.SavePage(ctx, SavePageInput{Slug: "notes/page", Title: "Page", Tags: []string{"keep"}, Body: "body", Pin: true})
	if err != nil {
		t.Fatal(err)
	}
	body := "changed"
	if _, err := a.UpdatePage(ctx, UpdatePageInput{Slug: "notes/page", BaseHash: created.BlobHash, Body: &body}); err != nil {
		t.Fatal(err)
	}
	view, err := a.ViewPage(ctx, "notes/page")
	if err != nil {
		t.Fatal(err)
	}
	if view.Title != "Page" || strings.Join(view.Tags, ",") != "keep" || !view.Pin {
		t.Fatalf("patch dropped metadata: %+v", view)
	}
	if view.Body != "changed" {
		t.Fatalf("patch body = %q, want %q", view.Body, "changed")
	}
}

// TestRenameReportsPartialLinkRepair verifies that when one backlink source
// cannot be rewritten the rename still commits and names the unrepaired source,
// rather than failing the whole operation or silently claiming success.
func TestRenameReportsPartialLinkRepair(t *testing.T) {
	ix, err := search.BuildIndex(nil)
	if err != nil {
		t.Fatal(err)
	}
	a, st := newMutationAPI(t, ix)
	ctx := writeCtx()

	if _, err := a.SavePage(ctx, SavePageInput{Slug: "notes/target", Title: "Old Title", Body: "target body"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SavePage(ctx, SavePageInput{Slug: "notes/source", Title: "Source", Body: "see [[Old Title]]"}); err != nil {
		t.Fatal(err)
	}

	// Drop the backlink source from the working tree without touching the index,
	// so the index still reports it while the repair read fails.
	if err := os.Remove(filepath.Join(st.Dir(), wiki.PageFile("notes/source"))); err != nil {
		t.Fatalf("removing backlink source: %v", err)
	}

	result, err := a.RenamePage(ctx, RenamePageInput{Slug: "notes/target", NewTitle: "New Title"})
	if err != nil {
		t.Fatalf("RenamePage with one unreachable backlink source = %v, want a committed rename", err)
	}
	if result.Slug != "notes/new-title" || result.BlobHash == "" {
		t.Fatalf("rename result = %+v, want committed notes/new-title", result)
	}
	if len(result.FailedLinks) != 1 || result.FailedLinks[0] != "notes/source" {
		t.Fatalf("FailedLinks = %v, want [notes/source]", result.FailedLinks)
	}
	if _, _, err := st.Read(wiki.PageFile("notes/new-title")); err != nil {
		t.Fatalf("rename is not durable: %v", err)
	}
}

// TestSavePageReplacementResetsOmittedMetadata verifies replacement semantics:
// an omitted metadata field resets to the operation's default.
func TestSavePageReplacementResetsOmittedMetadata(t *testing.T) {
	ix, err := search.BuildIndex(nil)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := newMutationAPI(t, ix)
	ctx := writeCtx()
	created, err := a.SavePage(ctx, SavePageInput{Slug: "notes/page", Title: "Page", Tags: []string{"old"}, Body: "body", Pin: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SavePage(ctx, SavePageInput{Slug: "notes/page", Title: "Page", Body: "body2", BaseHash: created.BlobHash}); err != nil {
		t.Fatal(err)
	}
	view, err := a.ViewPage(ctx, "notes/page")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Tags) != 0 || view.Pin {
		t.Fatalf("replacement kept omitted metadata: %+v", view)
	}
}

func TestRenameKeepsFolder(t *testing.T) {
	ix, err := search.BuildIndex(nil)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := newMutationAPI(t, ix)
	ctx := writeCtx()
	if _, err := a.SavePage(ctx, SavePageInput{Slug: "notes/guides/target", Title: "Old Title", Body: "body"}); err != nil {
		t.Fatal(err)
	}
	result, err := a.RenamePage(ctx, RenamePageInput{Slug: "notes/guides/target", NewTitle: "New Title"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Slug != "notes/guides/new-title" {
		t.Fatalf("renamed slug = %q, want notes/guides/new-title", result.Slug)
	}
}

func TestMoveTakesAttachmentsAndHistory(t *testing.T) {
	ix, err := search.BuildIndex(nil)
	if err != nil {
		t.Fatal(err)
	}
	a, st := newMutationAPI(t, ix)
	ctx := writeCtx()
	if _, err := st.Save(wiki.NamespaceConfigPath("notes"), []byte("index: home\nimage: page/pic.png\ntree:\n  - page\n  - other\n"), "configure", "tester", "tester@hmd.local"); err != nil {
		t.Fatal(err)
	}
	if err := a.RefreshNamespaces(); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveAttachment("notes/page", "pic.png", []byte("png"), nil, "add pic", "tester", "tester@hmd.local"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveAttachment("notes/page/child", "pic.png", []byte("child"), nil, "add child pic", "tester", "tester@hmd.local"); err != nil {
		t.Fatal(err)
	}
	body := "![a](" + wiki.AttachmentURL("notes/page", "pic.png") + ") ![b](" + wiki.AttachmentURL("notes/page/child", "pic.png") + ")"
	first, err := a.SavePage(ctx, SavePageInput{Slug: "notes/page", Title: "Page", Body: body})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.MovePage(ctx, MovePageInput{FromSlug: "notes/page", ToSlug: "notes/moved", BaseHash: first.BlobHash}); err != nil {
		t.Fatal(err)
	}

	view, err := a.ViewPage(ctx, "notes/moved")
	if err != nil {
		t.Fatal(err)
	}
	want := "![a](" + wiki.AttachmentURL("notes/moved", "pic.png") + ") ![b](" + wiki.AttachmentURL("notes/page/child", "pic.png") + ")"
	if view.Body != want {
		t.Errorf("moved body = %q, want %q", view.Body, want)
	}
	if _, ok := st.FindAttachment("notes/moved", "pic.png"); !ok {
		t.Error("attachment did not move with the page")
	}
	if _, ok := st.FindAttachment("notes/page", "pic.png"); ok {
		t.Error("attachment still under the old slug")
	}
	if _, ok := st.FindAttachment("notes/page/child", "pic.png"); !ok {
		t.Error("child page's attachment moved")
	}
	cfg := a.Namespaces()["notes"]
	if cfg.Image != "moved/pic.png" || len(cfg.Tree) != 2 || cfg.Tree[0] != "moved" {
		t.Errorf("namespace config = image %q tree %v, want it to follow the page", cfg.Image, cfg.Tree)
	}

	history, err := a.PageHistory(ctx, "notes/moved")
	if err != nil || len(history) != 2 {
		t.Fatalf("history = %+v, %v; want the move and the original save", history, err)
	}
	old, err := a.RevisionPage(ctx, "notes/moved", history[1].Hash)
	if err != nil || old.Body != body {
		t.Fatalf("pre-move revision = %+v, %v", old, err)
	}
}

func TestIndexPageStaysPut(t *testing.T) {
	ix, err := search.BuildIndex(nil)
	if err != nil {
		t.Fatal(err)
	}
	a, st := newMutationAPI(t, ix)
	ctx := writeCtx()
	if _, err := st.Save(wiki.NamespaceConfigPath("notes"), []byte("index: home\n"), "configure", "tester", "tester@hmd.local"); err != nil {
		t.Fatal(err)
	}
	if err := a.RefreshNamespaces(); err != nil {
		t.Fatal(err)
	}
	saved, err := a.SavePage(ctx, SavePageInput{Slug: "notes/home", Title: "Home", Body: "body"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.MovePage(ctx, MovePageInput{FromSlug: "notes/home", ToSlug: "notes/start", BaseHash: saved.BlobHash}); CategoryOf(err) != CategoryInvalidInput {
		t.Fatalf("moving the index page = %v, want invalid input", err)
	}
	result, err := a.RenamePage(ctx, RenamePageInput{Slug: "notes/home", NewTitle: "Welcome"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Slug != "notes/home" {
		t.Fatalf("renamed index slug = %q, want notes/home", result.Slug)
	}
	if view, err := a.ViewPage(ctx, "notes/home"); err != nil || view.Title != "Welcome" {
		t.Fatalf("index page after rename = %+v, %v", view, err)
	}
}
