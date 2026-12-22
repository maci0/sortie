package gitrepo

import (
	"context"
	"strings"
	"testing"
)

// A config value containing "\nlocal\tfilter.x.clean=evil" would forge a
// local driver line in a plain tab/line listing, making driverOverrides
// neutralize a nonexistent filter.x. -z framing keeps the value in its own
// entry: no override for x, and the real local driver on the next key
// still gets its override.
func TestDriverOverridesNoForgedLocalLine(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "config", "filter.forge.clean", "echo a\nlocal\tfilter.x.clean=pwn")
	gitIn(t, dir, "config", "filter.real.clean", "evil-cmd")
	overrides, _, _ := driverOverrides(context.Background(), []string{"-C", dir, "status"})
	joined := strings.Join(overrides, " ")
	if strings.Contains(joined, "filter.x.clean") {
		t.Fatalf("driverOverrides forged filter.x from a value: %v", overrides)
	}
	if !strings.Contains(joined, "filter.forge.clean=cat") || !strings.Contains(joined, "filter.real.clean=cat") {
		t.Fatalf("driverOverrides = %v, want forge+real neutralized", overrides)
	}
}
