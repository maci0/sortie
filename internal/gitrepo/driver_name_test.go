package gitrepo

import (
	"fmt"
	"os"
	"testing"
)

// git reads any driver name but one with a newline or NUL, whatever the name looks like.
func TestGitCtxIgnoresOddlyNamedDrivers(t *testing.T) {
	for _, name := range []string{"a;b", "a#b", `a"b`, "a[b", "a]b", `a\b`, "-a", "a..b", ".a", "a.", "", "a\x01b", "é"} {
		t.Run(fmt.Sprintf("%q", name), func(t *testing.T) {
			attr := "* filter=" + name + "\n"
			dir, script, sentinel := evilRepoAttrs(t, attr)
			gitIn(t, dir, "config", "filter."+name+".clean", script)
			if _, err := GitCtx(t.Context(), "-C", dir, "status", "--porcelain"); err != nil {
				t.Errorf("status: %v", err)
			}
			if _, err := os.Stat(sentinel); err == nil {
				t.Error("filter driver executed")
			}
		})
	}
}
