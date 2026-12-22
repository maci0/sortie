package gitrepo

import "testing"

// Driver-free subcommands skip driverOverrides' extra `git config --list`
// subprocess per GitCtx call; anything that can run a filter/textconv/merge
// driver (or is unknown) must keep paying it. Pin the fail-safe default so
// a future subcommand cannot silently join the free list.
func TestDriverFreeSubcommand(t *testing.T) {
	t.Parallel()
	for _, sub := range []string{"rev-parse", "rev-list", "config", "remote", "for-each-ref", "cat-file"} {
		if !driverFreeSubcommand(sub) {
			t.Errorf("driverFreeSubcommand(%q) = false, want true", sub)
		}
	}
	for _, sub := range []string{"status", "diff", "add", "log", "checkout", "merge", "fetch", ""} {
		if driverFreeSubcommand(sub) {
			t.Errorf("driverFreeSubcommand(%q) = true, want false (fail-safe listing)", sub)
		}
	}
}

func TestGitSubcommand(t *testing.T) {
	t.Parallel()
	if got := gitSubcommand([]string{"-C", "/repo", "status", "--porcelain"}); got != "status" {
		t.Errorf("gitSubcommand(-C) = %q, want status", got)
	}
	if got := gitSubcommand([]string{"-c", "core.pager=cat", "rev-parse", "HEAD"}); got != "rev-parse" {
		t.Errorf("gitSubcommand(-c) = %q, want rev-parse", got)
	}
	if got := gitSubcommand([]string{"status"}); got != "status" {
		t.Errorf("gitSubcommand(plain) = %q, want status", got)
	}
	if got := gitSubcommand(nil); got != "" {
		t.Errorf("gitSubcommand(nil) = %q, want empty", got)
	}
	if got := gitSubcommand([]string{"-C"}); got != "" {
		t.Errorf("gitSubcommand(dangling -C) = %q, want empty", got)
	}
}
