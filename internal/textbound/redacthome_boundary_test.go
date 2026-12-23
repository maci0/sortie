package textbound

import "testing"

// Tools quote or punctuate a path, so the home directory itself is rarely the last word or
// followed by a separator: it must still collapse, and a sibling sharing its prefix must not.
func TestRedactHomeEndsAtPunctuation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for in, want := range map[string]string{
		"fatal: detected dubious ownership in repository at '" + home + "'": "fatal: detected dubious ownership in repository at '~'",
		"open " + home + ": permission denied":                              "open ~: permission denied",
		`stat "` + home + `", then ` + home + "/x":                          `stat "~", then ~/x`,
		"cd " + home + "\nnext":                                             "cd ~\nnext",
		"(" + home + ")":                                                    "(~)",
		home + "2: no":                                                      home + "2: no",
		home + ".bak: no":                                                   home + ".bak: no",
		home + "-old/x":                                                     home + "-old/x",
		home + "é/x":                                                        home + "é/x",
	} {
		if got := RedactHome(in); got != want {
			t.Errorf("RedactHome(%q) = %q, want %q", in, got, want)
		}
	}
}

// A padded $HOME has two spellings, and one message can carry both.
func TestRedactHomeBothSpellings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home+"/")
	if got, want := RedactHome(home+"//a and "+home), "~/a and ~"; got != want {
		t.Errorf("RedactHome = %q, want %q", got, want)
	}
}

// Containers run with HOME=/, which names no user. Collapsing it would rewrite every "/".
func TestRedactHomeRoot(t *testing.T) {
	for _, home := range []string{"/", "//"} {
		t.Setenv("HOME", home)
		in := "clone https://github.com/o/r into /srv//r: no such file"
		if got := RedactHome(in); got != in {
			t.Errorf("HOME=%s: RedactHome(%q) = %q, want it unchanged", home, in, got)
		}
	}
}
