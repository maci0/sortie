package github

import (
	neturl "net/url"
	"strings"
	"testing"
)

// FuzzRepoEscaped fuzzes repoEscaped, the one builder of every /repos/
// API path. Its input is session.Repo, which a crafted session file or a
// git origin can shape, so an accepted value must stay exactly two bare
// [A-Za-z0-9._-] segments: a separator, "..", "?", "#", "%2f" or a
// control in either would escape the endpoint (or smuggle a query) when
// concatenated into api(). Acceptance must be lossless: the escaped form
// joined into the path template re-parses to exactly owner and name, and
// the session repo oracle (owner/name, no "."/".." component) holds.
func FuzzRepoEscaped(f *testing.F) {
	for _, s := range []string{
		"maci0/sortie",
		"a_b.c-d/e_f.g-h",
		"a/b",
		"A0._-/Z9._-",
		"../evil",
		"a/../b",
		"a/b/c",
		"./b",
		"a/.",
		"a/..",
		"a/b?x=1",
		"a/b#frag",
		"a/b c",
		"a%2Fb",
		"a/b%2f..",
		"a%2fb/c",
		"",
		"a/",
		"/b",
		"a/b\n-evil",
		"a",
		".",
		"..",
		"./x",
		"../x",
		"x/.",
		"x/..",
		"x/.git",
		".git/x",
		"a:b/c",
		"a/b;rm",
		`a\b/c`,
		"a/b\x00c",
		"a//b",
		"a/b/",
		"/a/b",
		"a@b/c",
		"a/b@evil.example",
		"café/repo",
		"é/b",
		"a/b\x00",
		"-/x",
		"a/-",
		"a/b\r\n",
		"a b/c",
		"a/b?per_page=100&page=2",
		"maci0/sortie.git",
		strings.Repeat("a", 64) + "/b",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, repo string) {
		if len(repo) > 512 {
			return
		}
		got, err := repoEscaped(repo)
		if err != nil {
			if got != "" {
				t.Fatalf("repoEscaped(%q) = %q with err %v, want empty", repo, got, err)
			}
			return
		}
		// Accepted => exactly owner/name over the bare-segment charset,
		// the session.validate repo oracle.
		owner, name, cut := strings.Cut(got, "/")
		if !cut || owner == "" || name == "" || strings.Contains(name, "/") ||
			owner == "." || owner == ".." || name == "." || name == ".." {
			t.Fatalf("repoEscaped(%q) = %q; not owner/name", repo, got)
		}
		for _, r := range got {
			if r != '/' && !('a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '.' || r == '_' || r == '-') {
				t.Fatalf("repoEscaped(%q) = %q; char %q outside bare-segment charset", repo, got, r)
			}
		}
		// PathEscape is the identity on this charset, so the accepted
		// form is the input itself: no decoding may alias two spellings
		// onto one endpoint.
		if got != repo {
			t.Fatalf("repoEscaped(%q) = %q, want identity on the bare charset", repo, got)
		}
		want := neturl.PathEscape(owner) + "/" + neturl.PathEscape(name)
		if got != want {
			t.Fatalf("repoEscaped(%q) = %q, want escaped %q", repo, got, want)
		}
		if strings.Count(got, "/") != 1 {
			t.Fatalf("repoEscaped(%q) = %q, want exactly one slash", repo, got)
		}
		if strings.ContainsAny(got, "?# \t\r\n%\\") {
			t.Fatalf("repoEscaped(%q) = %q contains URL-structural char", repo, got)
		}
		// Joined into the api() path template it must stay four path
		// segments with no query/fragment smuggled in.
		path := "/repos/" + got + "/keys?per_page=100&page=1"
		u, perr := neturl.Parse(path)
		if perr != nil {
			t.Fatalf("repoEscaped(%q) path %q does not parse: %v", repo, path, perr)
		}
		if u.RawQuery != "per_page=100&page=1" || u.Fragment != "" || u.User != nil {
			t.Fatalf("repoEscaped(%q) path %q reshaped query/fragment/user from the repo segment", repo, path)
		}
		parts := strings.Split(strings.TrimPrefix(u.Path, "/repos/"), "/keys")
		if len(parts) != 2 || parts[0] != got || parts[1] != "" {
			t.Fatalf("repoEscaped(%q) path %q splits as %q, want exactly %q before /keys", repo, path, parts, got)
		}
		// Re-parse the only path callers build from it: it must stay one
		// /repos/<owner>/<name>/... route with no query or fragment.
		ru, rperr := neturl.Parse("/repos/" + got + "/releases/latest")
		if rperr != nil || ru.RawQuery != "" || ru.ForceQuery || ru.Fragment != "" || ru.Path != "/repos/"+got+"/releases/latest" {
			t.Fatalf("repoEscaped(%q) = %q does not round-trip as one path: %v %q", repo, got, rperr, ru)
		}
		// Unescaping each segment recovers the validated owner/name.
		uo, err1 := neturl.PathUnescape(owner)
		un, err2 := neturl.PathUnescape(name)
		if err1 != nil || err2 != nil || uo != owner || un != name {
			t.Fatalf("repoEscaped(%q) segments %q/%q do not unescape to themselves (%q,%v / %q,%v)", repo, owner, name, uo, err1, un, err2)
		}
		// Round-trip: the escaped form re-validates unchanged.
		again, err := repoEscaped(got)
		if err != nil || again != got {
			t.Fatalf("repoEscaped round-trip: repoEscaped(%q) = %q, %v; want %q", got, again, err, got)
		}
	})
}
