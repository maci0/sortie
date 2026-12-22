package textbound

import "testing"

// A path carrying $HOME's own doubled separator (a padded TMPDIR builds
// one) is not matched by the cleaned spelling, so the username-bearing home
// reached shareable snippets verbatim; a padded $HOME concatenated with
// "/x" must render "~/x", not "~//x".
func TestRedactHomeDoubleSeparator(t *testing.T) {
	home := t.TempDir() + "//sub"
	t.Setenv("HOME", home)
	s := "fatal: cannot change to '" + home + "/proj': No such"
	want := "fatal: cannot change to '~/proj': No such"
	if got := RedactHome(s); got != want {
		t.Errorf("RedactHome(%q) = %q, want %q", s, got, want)
	}
	padded := t.TempDir() + "/"
	t.Setenv("HOME", padded)
	s = "fatal: cannot change to '" + padded + "/proj': No such"
	if got := RedactHome(s); got != want {
		t.Errorf("RedactHome(%q) = %q, want %q", s, got, want)
	}
}
