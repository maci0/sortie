package cli

import "testing"

func TestIsOlder(t *testing.T) {
	cases := []struct {
		tag, version string
		want         bool
	}{
		{"v0.1.2", "0.1.1", false},
		{"v0.2.0", "0.1.1", false},
		{"v1.0.0", "0.1.1", false},
		{"v0.1.1", "0.1.1", false},
		{"v0.1.0", "0.1.1", true},
		{"v0.10.0", "0.9.9", false},
		{"v0.9.9", "v0.10.0", true},
		{"v0.1.2", "dev", false},
		{"nightly", "0.1.1", false},
		{"v0.1", "0.1.1", false},
	}
	for _, c := range cases {
		if got := olderThree(c.tag, c.version); got != c.want {
			t.Errorf("olderThree(%q, %q) = %v, want %v", c.tag, c.version, got, c.want)
		}
	}
}

// update never downgrades. A go install ...@main build embeds a pseudo-version above the last
// release and below the next one.
func TestUpToDate(t *testing.T) {
	for _, c := range []struct {
		tag, version string
		want         bool
	}{
		{"v0.32.0", "0.32.0", true},
		{"v0.32.0", "0.33.0", true},
		{"v0.32.1", "0.32.0", false},
		{"v0.32.0", "0.32.1-0.20261223120000-079dd6e5b2a1", true},
		{"v0.32.0", "0.32.1-0.20261223120000-079dd6e5b2a1+dirty", true},
		{"v0.32.1", "0.32.1-0.20261223120000-079dd6e5b2a1", false},
		{"v0.33.0", "0.32.1-0.20261223120000-079dd6e5b2a1", false},
		{"v0.32.0", "0.32.0+dirty", false},
		{"v0.32.0", "dev", false},
	} {
		if got := upToDate(c.tag, c.version); got != c.want {
			t.Errorf("upToDate(%q, %q) = %v, want %v", c.tag, c.version, got, c.want)
		}
	}
}
