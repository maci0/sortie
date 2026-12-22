package github

import (
	"strings"
	"testing"

	"golang.org/x/text/unicode/norm"
)

// FuzzDeployKeyMaterial fuzzes deployKeyMaterial/sameDeployKey, the
// dedup gate for repo deploy keys. The listed key and title come from the
// GitHub API (listDeployKeys pages), the operator's pubkey from the local
// key file. FindDeployKey/AddDeployKey converge (no duplicate keys, no
// second key under the same title) only if material equality is exactly
// "same first two Fields" (type plus blob; comment and surrounding
// whitespace ignored) and title equality is exactly NFC equality. A
// fuzzed comment must never match a different blob, and a genuine match
// must survive any comment/whitespace/NFD respelling of either side.
func FuzzDeployKeyMaterial(f *testing.F) {
	for _, s := range []string{
		"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA comment",
		"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA",
		"  ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQ user@host  ",
		"ssh-ed25519\tAAAA\tcomment with spaces",
		"ecdsa-sha2-nistp256 AAAAE2VjZHNhLXNoYTItbmlzdHAyNTYAAAAIbmlzdHAyNTY=",
		"ssh-ed25519",
		"",
		"   ",
		"a b c d",
		"a\u00a0b c",  // NBSP is a Fields separator, like ASCII space
		"\ufeffa b c", // BOM rides the first field, does not vanish
		"ssh-ed25519 AAAA\nBBBB comment",
	} {
		f.Add(s, "ssh-ed25519 AAAA", "title")
		f.Add(" title ", "ssh-ed25519 AAAA comment", s)
	}
	f.Fuzz(func(t *testing.T, listed, want, title string) {
		if len(listed) > 512 || len(want) > 512 || len(title) > 256 {
			return
		}
		// Oracle for deployKeyMaterial: first two Fields joined by one
		// ASCII space; fewer fields collapse via TrimSpace of the whole.
		oracle := func(key string) string {
			fields := strings.Fields(key)
			if len(fields) >= 2 {
				return fields[0] + " " + fields[1]
			}
			return strings.TrimSpace(key)
		}
		for _, key := range []string{listed, want} {
			got := deployKeyMaterial(key)
			if exp := oracle(key); got != exp {
				t.Fatalf("deployKeyMaterial(%q) = %q, want %q (Fields oracle)", key, got, exp)
			}
			if again := deployKeyMaterial(got); again != got {
				t.Fatalf("deployKeyMaterial not idempotent: %q -> %q -> %q", key, got, again)
			}
			// A comment suffix (extra Fields or trailing whitespace)
			// must not change material: type+blob are the identity.
			if len(strings.Fields(key)) >= 2 {
				if m := deployKeyMaterial(key + " extra comment fields"); m != got {
					t.Fatalf("deployKeyMaterial(%q) = %q, comment suffix changed it to %q", key, got, m)
				}
				if m := deployKeyMaterial("  " + key + "  "); m != got {
					t.Fatalf("deployKeyMaterial(%q) = %q, padding changed it to %q", key, got, m)
				}
			}
			// Material never carries the comment: at most two Fields.
			if n := len(strings.Fields(got)); n > 2 {
				t.Fatalf("deployKeyMaterial(%q) = %q, want at most 2 fields (type+blob)", key, got)
			}
		}
		// sameDeployKey must be material equality AND NFC title equality,
		// with production's once-only caller-side normalization
		// (titleNFC = NFC(title), keyMaterial as above).
		k := deployKey{Title: title, Key: listed}
		got := sameDeployKey(norm.NFC.String(title), deployKeyMaterial(want), k)
		wantEq := oracle(listed) == oracle(want)
		if got != wantEq {
			t.Fatalf("sameDeployKey(title %q, listed %q, want %q) = %v, want material equality %v", title, listed, want, got, wantEq)
		}
		// Title respelled in NFD must still match its NFC form, and a
		// different blob must never match however the title compares.
		kNFD := deployKey{Title: norm.NFD.String(title), Key: listed}
		if gotNFD := sameDeployKey(norm.NFC.String(title), deployKeyMaterial(want), kNFD); gotNFD != got {
			t.Fatalf("sameDeployKey NFD-title respelling flipped result: NFC-title %v, NFD-title %v (listed %q, want %q, title %q)", got, gotNFD, listed, want, title)
		}
		if !wantEq && got {
			t.Fatalf("sameDeployKey manufactured a match: listed %q vs want %q material %q vs %q", listed, want, oracle(listed), oracle(want))
		}
	})
}
