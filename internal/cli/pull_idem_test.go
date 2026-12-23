package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Pulling the same uncommitted work twice leaves the same wip commit. git
// defaults the committer date to now, so without a fixed one (pinned via the
// environment, like the author date) each rerun mints a commit, moving the ref
// under the user and making rm's "already pulled" object check chase a moving
// hash.
func TestPullRerunSameWip(t *testing.T) {
	f := newFixture(t)
	repo := filepath.Join(f.remoteD, "repo")
	if err := os.WriteFile(filepath.Join(repo, "new.md"), []byte("fixed docs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.run("pull", f.s.ID); err != nil {
		t.Fatalf("first pull: %v", err)
	}
	first := git(t, f.local, "rev-parse", "sortie-"+f.s.ID+"/wip")
	// Cross a second boundary: git idents have second resolution, so
	// otherwise the test passes by clock luck even if each run mints anew.
	time.Sleep(1100 * time.Millisecond)
	if err := f.run("pull", f.s.ID); err != nil {
		t.Fatalf("second pull: %v", err)
	}
	second := git(t, f.local, "rev-parse", "sortie-"+f.s.ID+"/wip")
	if first != second {
		t.Errorf("wip moved across an unchanged rerun: %s -> %s", first, second)
	}
	if got := git(t, f.local, "show", "sortie-"+f.s.ID+"/wip:new.md"); got != "fixed docs" {
		t.Errorf("wip new.md = %q", got)
	}
	// The ref still names the pulled tree: rm accepts it as saved work.
	if !strings.Contains(git(t, f.local, "cat-file", "-p", second), "uncommitted work on the machine") {
		t.Errorf("wip commit lost its message:\n%s", git(t, f.local, "cat-file", "-p", second))
	}
}

// A ref the machine no longer has leaves the local namespace on the next
// pull: committed wip is no longer "uncommitted work on the machine", and
// a machine reset to the base has nothing to salvage.
func TestPullDropsRefsGoneFromMachine(t *testing.T) {
	f := newFixture(t)
	repo := filepath.Join(f.remoteD, "repo")
	if err := os.WriteFile(filepath.Join(repo, "new.md"), []byte("fixed docs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.run("pull", f.s.ID); err != nil {
		t.Fatalf("first pull: %v", err)
	}
	ns := "refs/remotes/sortie-" + f.s.ID
	git(t, repo, "add", "new.md")
	git(t, repo, "-c", "user.name=t", "-c", "user.email=t@e.c", "commit", "-qm", "docs")
	if err := f.run("pull", f.s.ID); err != nil {
		t.Fatalf("pull after commit: %v", err)
	}
	if refs := git(t, f.local, "for-each-ref", "--format=%(refname)", ns); strings.Contains(refs, "/wip") {
		t.Errorf("wip ref survived the commit on the machine: %s", refs)
	}
	git(t, repo, "reset", "-q", "--hard", f.s.Base)
	if err := f.run("pull", f.s.ID); err != nil {
		t.Fatalf("pull after reset: %v", err)
	}
	if refs := git(t, f.local, "for-each-ref", "--format=%(refname)", ns); refs != "" {
		t.Errorf("refs survived a machine with nothing new: %s", refs)
	}
}

// A machine with several branches fills the namespace with one ref each, and a
// reset to the base drops them all: dropPulledRefs deletes them in one
// update-ref transaction, so a multi-ref namespace must come back empty too.
func TestPullDropsMultiRefNamespace(t *testing.T) {
	f := newFixture(t)
	repo := filepath.Join(f.remoteD, "repo")
	git(t, repo, "branch", "second")
	if err := f.run("pull", f.s.ID); err != nil {
		t.Fatalf("pull: %v", err)
	}
	ns := "refs/remotes/sortie-" + f.s.ID
	if refs := git(t, f.local, "for-each-ref", "--format=%(refname:short)", ns); !strings.Contains(refs, "/second") {
		t.Fatalf("pull fetched no ref for the second branch: %s", refs)
	}
	git(t, repo, "reset", "-q", "--hard", f.s.Base)
	git(t, repo, "branch", "-f", "second", f.s.Base)
	if err := f.run("pull", f.s.ID); err != nil {
		t.Fatalf("pull after reset: %v\n%s", err, f.err)
	}
	if !strings.Contains(f.err.String(), "no new commits") {
		t.Fatalf("pull of a reset machine = %q, want the no-new-commits notice", f.err)
	}
	if refs := git(t, f.local, "for-each-ref", "--format=%(refname)", ns); refs != "" {
		t.Errorf("refs survived several branches reset to the base: %s", refs)
	}
}

// A machine that adds tags to its bundle plants none in the local repo, where a tag "main" or
// "origin/main" would win over the branch of that name in every later git command.
func TestPullIgnoresTagsFromMachine(t *testing.T) {
	f := newFixture(t)
	repo := filepath.Join(f.remoteD, "repo")
	git(t, repo, "tag", "v1.0.0")
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	stub := t.TempDir()
	script := "#!/bin/sh\ncase \" $* \" in *' bundle create '*) set -- \"$@\" --tags ;; esac\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(stub, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", stub+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := f.run("pull", f.s.ID); err != nil {
		t.Fatalf("pull: %v\n%s", err, f.err)
	}
	ns := "refs/remotes/sortie-" + f.s.ID
	if refs := git(t, f.local, "for-each-ref", "--format=%(refname)", ns); refs != ns+"/main\n"+ns+"/ref/tags/v1.0.0" {
		t.Errorf("pulled refs = %q, want the branch main and the tag beside it", refs)
	}
	if tags := git(t, f.local, "tag", "--list"); tags != "" {
		t.Errorf("the machine's bundle created local tags: %q", tags)
	}
}
