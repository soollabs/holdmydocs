package api

import (
	"context"
	"fmt"
	"strings"
	"time"

	"hmd/internal/store"
	"hmd/internal/wiki"
)

// Commit is one caller-visible repository commit.
type Commit struct {
	Hash    string
	Message string
	Author  string
	When    time.Time
	Files   []string
}

// Revision is one committed revision of a single page.
type Revision struct {
	Hash    string
	Message string
	Author  string
	When    time.Time
}

// RevisionPage is a page read back at a historical commit.
type RevisionPage struct {
	Slug  string
	Title string
	Tags  []string
	Body  string
	When  time.Time
}

// DefaultRecentChanges and MaxRecentChanges bound a RecentChanges call.
const (
	DefaultRecentChanges = 20
	MaxRecentChanges     = 200
)

// RecentChanges returns the newest commits the caller may see, limited to n
// commits before access filtering. A commit is omitted unless every file it
// touches falls inside the caller's namespace access, so a commit spanning
// multiple namespaces is only visible to a caller allowed all of them.
func (a *API) RecentChanges(ctx context.Context, limit int) ([]Commit, error) {
	if err := a.RequireScope(ctx, ScopeRead); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = DefaultRecentChanges
	}
	if limit > MaxRecentChanges {
		return nil, InvalidInput(fmt.Sprintf("limit must be at most %d", MaxRecentChanges), nil)
	}
	commits, err := a.store.RecentCommits(limit)
	if store.IsNoCommits(err) {
		return []Commit{}, nil
	}
	if err != nil {
		return nil, Unavailable("reading recent changes", err)
	}
	out := make([]Commit, 0, len(commits))
	for _, commit := range commits {
		if !a.commitAllowed(ctx, commit.Files) {
			continue
		}
		out = append(out, Commit{
			Hash: commit.Hash, Message: commit.Message, Author: commit.Author,
			When: commit.When, Files: commit.Files,
		})
	}
	return out, nil
}

// PageHistory returns the committed revisions of an accessible page, newest
// first.
func (a *API) PageHistory(ctx context.Context, slug string) ([]Revision, error) {
	if err := a.RequireScope(ctx, ScopeRead); err != nil {
		return nil, err
	}
	if !wiki.ValidPageSlug(slug) {
		return nil, InvalidInput("invalid page identifier", nil)
	}
	if !a.CanReadSlug(ctx, slug) {
		return nil, Forbidden("namespace access denied")
	}
	history, err := a.store.History(wiki.PageFile(slug))
	if store.IsNoCommits(err) {
		// Pages in a repository without commits have no revisions yet.
		return []Revision{}, nil
	}
	if err != nil {
		return nil, Unavailable("reading page history", err)
	}
	revisions := make([]Revision, 0, len(history))
	for _, commit := range history {
		if !a.commitAllowed(ctx, []string{commit.Path}) {
			continue
		}
		revisions = append(revisions, Revision{
			Hash: commit.Hash, Message: commit.Message, Author: commit.Author, When: commit.When,
		})
	}
	return revisions, nil
}

// RevisionPage reads one historical revision of an accessible page and the
// time of that commit.
func (a *API) RevisionPage(ctx context.Context, slug, hash string) (*RevisionPage, error) {
	if err := a.RequireScope(ctx, ScopeRead); err != nil {
		return nil, err
	}
	if !wiki.ValidPageSlug(slug) {
		return nil, InvalidInput("invalid page identifier", nil)
	}
	if !a.CanReadSlug(ctx, slug) {
		return nil, Forbidden("namespace access denied")
	}
	commit, err := a.revisionCommit(ctx, slug, hash)
	if err != nil {
		return nil, err
	}
	content, err := a.store.FileAt(commit.Path, hash)
	if err != nil {
		return nil, NotFoundCause("revision not found", err)
	}
	page := wiki.ParsePage(slug, content)
	return &RevisionPage{Slug: page.Slug, Title: page.Title, Tags: page.Tags, Body: page.Body, When: commit.When}, nil
}

// revisionCommit finds a commit in a page's history, which may name an
// earlier path of the page.
func (a *API) revisionCommit(ctx context.Context, slug, hash string) (store.CommitInfo, error) {
	history, err := a.store.History(wiki.PageFile(slug))
	if err != nil && !store.IsNoCommits(err) {
		return store.CommitInfo{}, Unavailable("reading page history", err)
	}
	for _, commit := range history {
		if commit.Hash == hash && a.commitAllowed(ctx, []string{commit.Path}) {
			return commit, nil
		}
	}
	return store.CommitInfo{}, NotFound("revision not found")
}

// commitAllowed reports whether every file a commit touches lies within the
// caller's namespace access. Page files resolve to their page's namespace and
// attachment files to their owning page's namespace; configuration, hidden and
// otherwise unrecognised paths are never exposed.
func (a *API) commitAllowed(ctx context.Context, files []string) bool {
	if len(files) == 0 {
		return false
	}
	for _, path := range files {
		namespace, ok := commitPathNamespace(path)
		if !ok || !a.CanReadNamespace(ctx, namespace) {
			return false
		}
	}
	return true
}

// commitPathNamespace resolves a repository-relative commit path to the
// namespace whose access governs it.
func commitPathNamespace(path string) (string, bool) {
	if owner, _, ok := store.ParseAttachmentPath(path); ok {
		namespace, _ := wiki.NamespaceFor(owner)
		return namespace, true
	}
	if strings.HasPrefix(path, ".") || !strings.HasSuffix(path, ".md") {
		return "", false
	}
	slug := strings.TrimSuffix(path, ".md")
	if !wiki.ValidPageSlug(slug) {
		return "", false
	}
	namespace, _ := wiki.NamespaceFor(slug)
	return namespace, true
}

// PageDiff returns the unified diff between two committed revisions of an
// accessible page. Both revisions must belong to the page's accessible history.
func (a *API) PageDiff(ctx context.Context, slug, fromHash, toHash string) (string, error) {
	if err := a.RequireScope(ctx, ScopeRead); err != nil {
		return "", err
	}
	if !wiki.ValidPageSlug(slug) {
		return "", InvalidInput("invalid page identifier", nil)
	}
	if !a.CanReadSlug(ctx, slug) {
		return "", Forbidden("namespace access denied")
	}
	fromCommit, err := a.revisionCommit(ctx, slug, fromHash)
	if err != nil {
		return "", err
	}
	toCommit, err := a.revisionCommit(ctx, slug, toHash)
	if err != nil {
		return "", err
	}
	diff, err := a.store.DiffPaths(fromCommit.Path, fromHash, toCommit.Path, toHash)
	if err != nil {
		return "", Unavailable("diffing page revisions", err)
	}
	return diff, nil
}
