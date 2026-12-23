package gitrepo

import (
	"context"
	"os"
	"strings"
	"testing"
)

// A cloned repo config can name filter/textconv drivers a committed
// .gitattributes selects; git runs those attacker-chosen commands on plain
// status (clean) and diff (textconv). The static -c prefix cannot cover
// unknown driver names (a wildcard -c filter.*.clean is ignored), so GitCtx
// must neutralize each configured driver by name.
func TestGitCtxIgnoresRepoLocalFilterDrivers(t *testing.T) {
	dir, script, sentinel := evilRepoAttrs(t, "* filter=evil diff=evil\n")
	// Plant drivers only after the repo exists, as a crafted clone would.
	gitIn(t, dir, "config", "filter.evil.clean", script)
	gitIn(t, dir, "config", "filter.evil.smudge", script)
	gitIn(t, dir, "config", "diff.evil.textconv", script)
	for _, args := range [][]string{
		{"-C", dir, "status", "--porcelain"},
		{"-C", dir, "diff", "--no-ext-diff"}, // --stat runs no textconv, the pinned diff.external fails a plain diff
	} {
		if _, err := GitCtx(context.Background(), args...); err != nil {
			t.Fatalf("GitCtx %v: %v", args, err)
		}
		if _, err := os.Stat(sentinel); err == nil {
			t.Fatalf("repo-local driver executed during GitCtx %v", args)
		}
	}
	// A driver planted only via the environment must not run either:
	// sanitizedGitEnv strips GIT_CONFIG_* so git never sees it.
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "filter.envdrv.clean")
	t.Setenv("GIT_CONFIG_VALUE_0", script)
	for _, kv := range sanitizedGitEnv() {
		if strings.HasPrefix(kv, "GIT_CONFIG_COUNT") ||
			strings.HasPrefix(kv, "GIT_CONFIG_KEY_") ||
			strings.HasPrefix(kv, "GIT_CONFIG_VALUE_") {
			t.Fatalf("env driver config survived sanitizedGitEnv: %q", kv)
		}
	}
}
