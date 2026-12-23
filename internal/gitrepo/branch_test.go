package gitrepo

import "testing"

// ValidBranch is the argv-injection gate for a branch name that later
// becomes a remote `clone --branch` / checkout word: a leading '-' would be
// read as a git option there (including --upload-pack= command execution),
// and ref-format violations must be refused at Check, before any session or
// remote command is built. Cases pin valid shapes Check must accept and
// dangerous shapes it must refuse.
func TestValidBranch(t *testing.T) {
	t.Parallel()
	valid := []string{"main", "feature/x", "release-1.2", "fix_bug", "a.b", "v1.0.0", "user/topic-name_1", "\u00a0lead"}
	for _, name := range valid {
		if !ValidBranch(name) {
			t.Errorf("ValidBranch(%q) = false, want true", name)
		}
	}
	invalid := []string{
		"",   // empty
		"-x", // leading dash: option injection on the machine
		"--upload-pack=touch pwned",
		"/lead",                                                 // leading slash
		"trail/",                                                // trailing slash
		"trail.",                                                // trailing dot
		"a..b",                                                  // dot-dot (ref-format + traversal)
		"a//b",                                                  // double slash
		"a@{b}",                                                 // reflog syntax
		"@",                                                     // sole @ is HEAD shorthand
		"a.lock",                                                // .lock suffix
		"a b", "a~b", "a^b", "a:b", "a?b", "a*b", "a[b", "a\\b", // banned chars
		"a\tb", "a\nb", "a\x7fb", // control chars
		"caf\xe9", "a\x85b", // invalid UTF-8: session JSON cannot store it
	}
	for _, name := range invalid {
		if ValidBranch(name) {
			t.Errorf("ValidBranch(%q) = true, want false", name)
		}
	}
	// Transition points: valid and invalid differ by one character or suffix.
	for _, tc := range []struct {
		name string
		want bool
	}{
		{"x.y", true},
		{"x.", false},
		{"x/y", true},
		{"x//y", false},
		{"x.lock", false},
		{"x.locky", true},
		{"@x", true},
		{"x@", true},
		{".x", false}, // git check-ref-format refuses these in any component
		{"x/.y", false},
		{"x.lock/y", false},
		{"x/y.z", true},
	} {
		if got := ValidBranch(tc.name); got != tc.want {
			t.Errorf("ValidBranch(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}
