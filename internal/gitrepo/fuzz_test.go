package gitrepo

import (
	"strings"
	"testing"
)

// FuzzParseGitHubRemote fuzzes the git-origin parser. Its result becomes
// session.Repo (persisted via session.Load/validate) and is interpolated
// into GitHub API paths (/repos/<repo>/keys) and remote shell commands, so
// anything accepted must satisfy session.validate's repo shape: exactly
// owner/name, each [A-Za-z0-9._-], no "."/".." component, no
// control/whitespace. The oracle is restated rather than importing session,
// so the harness has no cycle risk and stays a pure function of the regex
// contract.
func FuzzParseGitHubRemote(f *testing.F) {
	for _, s := range []string{
		"git@github.com:maci0/zos.git",
		"git@github.com:maci0/zos",
		"https://github.com/maci0/zos.git",
		"https://github.com/maci0/zos/",
		"ssh://git@github.com/maci0/my.repo.git",
		"github.com/maci0/zos.git",
		"https://gitlab.com/maci0/zos.git",
		"/srv/git/zos.git",
		"git@github.com:maci0/zos.git/extra",
		"https://github.com/maci0",
		"https://github.com/maci0/zos.git?x=1",
		"git@github.com:maci0/zos.git\nhttps://evil.example/x/y",
		"git@github.com:../zos.git",
		"git@github.com:maci0/..git",
		"git@github.com:maci0/.git",
		"ssh://git@github.com/maci0/zos.git/",
		"https://github.com/./zos",
		"https://github.com/maci0/zos.git\n",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, url string) {
		if len(url) > 512 {
			return
		}
		got, ok := ParseGitHubRemote(url)
		if !ok {
			if got != "" {
				t.Fatalf("ParseGitHubRemote(%q) = %q,false; want empty on reject", url, got)
			}
			return
		}
		// Accepted form is exactly owner/name (restates session.validate).
		owner, name, cut := strings.Cut(got, "/")
		if !cut || owner == "" || name == "" || strings.Contains(name, "/") ||
			owner == "." || owner == ".." || name == "." || name == ".." {
			t.Fatalf("ParseGitHubRemote(%q) = %q; not owner/name", url, got)
		}
		for _, r := range got {
			if r != '/' && !('a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '.' || r == '_' || r == '-') {
				t.Fatalf("ParseGitHubRemote(%q) = %q; char %q outside session repo charset", url, got, r)
			}
		}
		// Re-parsing a canonical spelling returns the accepted repo unchanged
		// (no hidden prefix/suffix the regex swallowed).
		canonical := "https://github.com/" + got + ".git"
		if again, ok := ParseGitHubRemote(canonical); !ok || again != got {
			t.Fatalf("ParseGitHubRemote(%q) = %q; canonical %q re-parses as %q,%v", url, got, canonical, again, ok)
		}
	})
}
