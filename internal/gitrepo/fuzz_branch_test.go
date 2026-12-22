package gitrepo

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// FuzzValidBranch fuzzes ValidBranch, the argv-injection gate for a branch
// name that later becomes a remote clone --branch / checkout word: a
// leading '-' would be read as a git option there (including
// --upload-pack= command execution), and ref-format violations (controls,
// banned chars, "..", "//", "@{", trailing ".lock"/"."/"/") must refuse
// before any session or remote command is built from it. Accepted names
// must satisfy the contract restated here (the session.validate branch
// oracle plus the format-rune bans): Check is the early, named gate, and a
// branch it accepts must be able to Save.
func FuzzValidBranch(f *testing.F) {
	for _, s := range []string{
		"main",
		"feature/x",
		"release-1.2",
		"fix_bug",
		"a.b",
		"v1.0.0",
		"user/topic-name_1",
		"\u00a0lead",
		"emoji- branch", // ASCII space: rejected below as a seed
		"feature/branch-🔥",
		"café/déjà",
		"e\u0301tude",
		"x\ufe0f",
		"",
		"-x",
		"--upload-pack=touch pwned",
		"/lead",
		"trail/",
		"trail.",
		"a..b",
		"a//b",
		"a@{b}",
		"@",
		"@x",
		"x@",
		"a.lock",
		"x.locky",
		"a b", "a~b", "a^b", "a:b", "a?b", "a*b", "a[b", "a\\b",
		"a\tb", "a\nb", "a\x7fb", "a\x85b", "a\x9fb",
		"a\u00adb",
		"a\u202eb",
		"a\u200bb",
		"a\ufeffb",
		"a\u034fb",
		"a\u180eb",
		"..",
		".lock",
		"a.",
		"a/",
		"a//",
		"--help",
		"-",
		"/",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, name string) {
		if len(name) > 512 {
			return
		}
		if !ValidBranch(name) {
			return
		}
		// Accepted => never an option, never a ref-format violation, and
		// storable: session JSON cannot hold invalid UTF-8.
		if !utf8.ValidString(name) {
			t.Fatalf("ValidBranch(%q) accepted invalid UTF-8", name)
		}
		if name == "" || strings.HasPrefix(name, "-") || strings.HasPrefix(name, "/") ||
			strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".") ||
			strings.HasSuffix(name, ".lock") || strings.Contains(name, "..") ||
			strings.Contains(name, "//") || strings.Contains(name, "@{") || name == "@" {
			t.Fatalf("ValidBranch(%q) accepted unsafe shape", name)
		}
		for _, r := range name {
			if r < 0x20 || (r >= 0x7f && r <= 0x9f) || r == 0xad || r == 0x061c || r == 0x180e ||
				r == 0x034f || r == 0x115f || r == 0x1160 || r == 0x17b4 || r == 0x17b5 ||
				(r >= 0x200b && r <= 0x200f) || (r >= 0x2028 && r <= 0x202e) ||
				(r >= 0x2060 && r <= 0x206f) || r == 0xfeff ||
				(r >= 0xfff9 && r <= 0xfffb) ||
				strings.ContainsRune(" ~^:?*[\\", r) {
				t.Fatalf("ValidBranch(%q) accepted banned rune %U", name, r)
			}
			if unicode.IsControl(r) || r == '\n' || r == '\r' {
				t.Fatalf("ValidBranch(%q) accepted control rune %U", name, r)
			}
		}
		// session.validate restates these shapes, so an accepted branch must
		// not carry the session-side bans either (ASCII space is in both).
		if strings.ContainsAny(name, " ~^:?*[") || strings.Contains(name, "\\") {
			t.Fatalf("ValidBranch(%q) accepted a name session.validate refuses", name)
		}
	})
}
