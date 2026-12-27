package cli

import (
	"html"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/remote"
)

const siteDir = "../../site"

func sitePage(t *testing.T) string {
	t.Helper()
	page, err := os.ReadFile(filepath.Join(siteDir, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	return string(page)
}

// The project page offers every command for copying, so each one has to parse.
func TestSiteCommandsParse(t *testing.T) {
	t.Setenv("K0S_TOKEN", "token") // -e NAME reads it
	tag := regexp.MustCompile(`<[^>]+>`)
	known := map[string]bool{}
	for _, c := range schemaCommands {
		known[strings.Fields(c.Name)[0]] = true
	}
	runs := 0
	for _, m := range regexp.MustCompile(`<div class="command"><code>(.*?)</code>`).FindAllStringSubmatch(sitePage(t), -1) {
		text := html.UnescapeString(tag.ReplaceAllString(m[1], ""))
		words := strings.Fields(text)
		if words[0] != "sortie" {
			if text != "go install github.com/maci0/sortie/cmd/sortie@main" {
				t.Errorf("unexpected command %q", text)
			}
			continue
		}
		words = words[1:]
		if len(words) > 2 && words[0] == "-o" {
			words = words[2:]
		}
		if !known[words[0]] {
			t.Errorf("%q: unknown command %q", text, words[0])
		}
		if words[0] == "run" {
			runs++
			if _, err := parseRunFlags(words[1:]); err != nil {
				t.Errorf("%q: %v", text, err)
			}
		}
	}
	if runs == 0 {
		t.Error("found no sortie run command on the page")
	}
}

func TestSiteListsEveryProfile(t *testing.T) {
	page := sitePage(t)
	want := remote.Profiles()
	for name, pattern := range map[string]string{
		"choices": `name="profile" value="([^"]+)"`,
		"details": `<article data-profile="([^"]+)"`,
	} {
		var got []string
		for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(page, -1) {
			got = append(got, m[1])
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("profile %s = %v, want %v", name, got, want)
		}
	}
	if n := len(want) - 1; n != 20 || !slices.Contains(want, "custom") || !strings.Contains(page, "Twenty are built in") {
		t.Errorf("there are %d built-in profiles; update the count in the page's profile section", n)
	}
	if _, err := parseRunFlags([]string{"-d", "--replicas=257", "shell"}); err == nil || !strings.Contains(page, `max="256"`) {
		t.Error("the replica slider does not end at the CLI's limit")
	}
}

// GitHub Pages serves the directory as it is, so every relative reference needs its file.
func TestSiteFilesExist(t *testing.T) {
	refs := regexp.MustCompile(`(?:href|src)="([^":#]+)"`).FindAllStringSubmatch(sitePage(t), -1)
	css, err := os.ReadFile(filepath.Join(siteDir, "style.css"))
	if err != nil {
		t.Fatal(err)
	}
	refs = append(refs, regexp.MustCompile(`url\("([^"]+)"\)`).FindAllStringSubmatch(string(css), -1)...)
	if len(refs) < 10 {
		t.Fatalf("found only %d relative references", len(refs))
	}
	for _, m := range refs {
		if _, err := os.Stat(filepath.Join(siteDir, filepath.FromSlash(m[1]))); err != nil {
			t.Error(err)
		}
	}
}
