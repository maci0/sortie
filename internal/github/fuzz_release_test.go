package github

import (
	"github.com/maci0/sortie/internal/version"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// FuzzReleaseTag fuzzes validReleaseTag plus version.Parse/version.Compare (the shared release-tag parser).
// The tag comes from the GitHub API document (FetchLatest), not the
// operator, and becomes a path component via
// filepath.Join(cacheDir, "releases", repo, tag, bin) and a prune victim
// name under the per-repo dir. Anything validReleaseTag accepts must stay
// one plain component (no separators, "..", leading dot/dash or
// controls), or a spoofed release writes an executable outside the
// cache. Anything version.Parse accepts must re-encode as its canonical
// dot-joined decimal form and compare consistently (antisymmetric,
// reflexive); a wrapped huge component would flip cache pruning order.
func FuzzReleaseTag(f *testing.F) {
	for _, s := range []string{
		"v1.2.3",
		"1.2.3",
		"v0.0.0",
		"v10.20.30",
		"v1.2",
		"1",
		"v1.2.3.4.5",
		"v01.02.003",
		"v9223372036854775807.0.0",
		"v9223372036854775808.0.0",
		"v99999999999999999999999999.0.0",
		"../evil",
		"v1..2",
		"..",
		".hidden",
		"-dash",
		"a/b",
		`a\b`,
		"v1.2.3-rc1",
		"v1.2.3+build",
		"",
		"v",
		"v1.2.3\nnext",
		"release_2026-12-07",
		strings.Repeat("a", 64),
		strings.Repeat("a", 65),
		strings.Repeat("9", 100) + ".0.0",
	} {
		f.Add(s, "v1.2.3")
		f.Add("v1.2.3", s)
	}
	f.Fuzz(func(t *testing.T, tag, other string) {
		if len(tag) > 512 || len(other) > 512 {
			return
		}
		if validReleaseTag(tag) {
			// Accepted => exactly one safe path component: the join lands
			// directly under the parent, never escaping or collapsing onto it.
			joined := filepath.Join("cache", "releases", "o/r", tag, "bin")
			wantParent := filepath.Join("cache", "releases", "o/r")
			if filepath.Dir(joined) != filepath.Join(wantParent, tag) {
				t.Fatalf("validReleaseTag(%q) accepted, but Join escapes: %q", tag, joined)
			}
			for _, r := range tag {
				ok := 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '.' || r == '_' || r == '-'
				if !ok {
					t.Fatalf("validReleaseTag(%q) accepted char %q outside token charset", tag, r)
				}
			}
			if tag == "" || len(tag) > 64 || tag[0] == '.' || tag[0] == '-' || strings.Contains(tag, "..") {
				t.Fatalf("validReleaseTag(%q) accepted unsafe shape", tag)
			}
			if filepath.Base(tag) != tag {
				t.Fatalf("validReleaseTag(%q) accepted multi-component tag", tag)
			}
		}
		parts, ok := version.Parse(tag)
		if !ok {
			if parts != nil {
				t.Fatalf("version.Parse(%q) = %v,false; want nil on reject", tag, parts)
			}
		} else {
			// Accepted => canonical re-encode, non-negative, no overflow lie:
			// the joined decimals are digit components only (leading
			// zeros normalize away).
			var sb strings.Builder
			for i, n := range parts {
				if n < 0 {
					t.Fatalf("version.Parse(%q) component %d = %d, want >= 0", tag, i, n)
				}
				if i > 0 {
					sb.WriteByte('.')
				}
				sb.WriteString(strconv.FormatInt(n, 10))
			}
			parsed2, ok2 := version.Parse(sb.String())
			if !ok2 {
				t.Fatalf("version.Parse(%q) = %v, but canonical %q does not re-parse", tag, parts, sb.String())
			}
			if len(parsed2) != len(parts) {
				t.Fatalf("version.Parse(%q) canonical %q component count drift", tag, sb.String())
			}
			for i := range parts {
				if parsed2[i] != parts[i] {
					t.Fatalf("version.Parse(%q) canonical %q component %d drift: %d != %d", tag, sb.String(), i, parsed2[i], parts[i])
				}
			}
			// Within the length cap, a parseable tag's canonical form is
			// also a valid release tag (digits/dots, no "..", not dot-led).
			if len(sb.String()) <= 64 && !validReleaseTag(sb.String()) {
				t.Fatalf("version.Parse(%q) canonical %q rejected by validReleaseTag", tag, sb.String())
			}
		}
		// Ordering must be antisymmetric and reflexive even on junk pairs:
		// pruneReleaseCache feeds it raw directory names, parsed the same way.
		pa, _ := version.Parse(tag)
		pb, _ := version.Parse(other)
		ab, ba := version.Compare(pa, pb), version.Compare(pb, pa)
		if ab != -ba {
			t.Fatalf("version.Compare(%q,%q)=%d not antisymmetric (%d)", tag, other, ab, ba)
		}
		if c := version.Compare(pa, pa); c != 0 {
			t.Fatalf("version.Compare(%q,%q)=%d, want 0", tag, tag, c)
		}
		if ab < -1 || ab > 1 {
			t.Fatalf("version.Compare(%q,%q)=%d, want -1/0/1", tag, other, ab)
		}
	})
}
