package store

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// TestDiffCommitsStopsAtKnownHistory pins that merging a branch that started
// before the old head reports only the new commits, each with its own files.
func TestDiffCommitsStopsAtKnownHistory(t *testing.T) {
	dir := t.TempDir()
	repo, err := git.PlainInit(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	commit := func(name string, parents ...plumbing.Hash) plumbing.Hash {
		t.Helper()
		if len(parents) > 0 {
			if err := wt.Reset(&git.ResetOptions{Commit: parents[0], Mode: git.HardReset}); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := wt.Add(name); err != nil {
			t.Fatal(err)
		}
		hash, err := wt.Commit(name, &git.CommitOptions{
			Author:  &object.Signature{Name: "editor", Email: "editor@example.org", When: time.Now()},
			Parents: parents,
		})
		if err != nil {
			t.Fatal(err)
		}
		return hash
	}
	root := commit("root.md")
	base := commit("base.md", root)
	oldHead := commit("old.md", base)
	branch := commit("branch.md", base)
	merge := commit("merge.md", oldHead, branch)

	result, err := (&Store{repo: repo}).diffCommits(oldHead, merge)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, c := range result.Commits {
		got[c.Message] = c.Files
	}
	if len(got) != 2 || !slices.Equal(got["merge.md"], []string{"merge.md"}) || !slices.Equal(got["branch.md"], []string{"branch.md"}) {
		t.Errorf("commits = %v, want only merge.md and branch.md with their own files", got)
	}

	first, err := repo.CommitObject(root)
	if err != nil {
		t.Fatal(err)
	}
	if files, err := commitFiles(first); err != nil || !slices.Equal(files, []string{"root.md"}) {
		t.Errorf("root commit files = %v, %v, want root.md", files, err)
	}
}
