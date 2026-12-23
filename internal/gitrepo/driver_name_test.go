package gitrepo

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// git reads any driver name but one with a newline or NUL, whatever the name looks like.
func TestGitCtxIgnoresOddlyNamedDrivers(t *testing.T) {
	names := []string{"a;b", "a#b", `a"b`, "a[b", "a]b", `a\b`, "-a", "a..b", ".a", "a.", "", "a\x01b", "é"}
	var attrs strings.Builder
	for i, name := range names {
		fmt.Fprintf(&attrs, "f%d filter=%s\n", i, name)
	}
	dir, _, sentinel := evilRepoAttrs(t, attrs.String())
	for i := range names {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprint("f", i)), []byte("aaaa\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "files")
	for i, name := range names {
		gitIn(t, dir, "config", "filter."+name+".clean", fmt.Sprintf("touch '%s-%d'; cat", sentinel, i))
		path := filepath.Join(dir, fmt.Sprint("f", i))
		if err := os.WriteFile(path, []byte("bbbb\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		stale(t, path)
	}
	if _, err := GitCtx(t.Context(), "-C", dir, "status", "--porcelain"); err != nil {
		t.Errorf("status: %v", err)
	}
	for i, name := range names {
		if _, err := os.Stat(fmt.Sprintf("%s-%d", sentinel, i)); err == nil {
			t.Errorf("filter driver %q executed", name)
		}
	}
}
