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

func TestSiteNumbersMatchTheCLI(t *testing.T) {
	page := sitePage(t)
	profiles := slices.DeleteFunc(remote.Profiles(), func(name string) bool { return name == "custom" })
	if len(profiles) != 21 || !strings.Contains(page, "one of twenty-one <a") {
		t.Errorf("there are %d built-in profiles; update the count on the page and in this test", len(profiles))
	}
	_, err := parseRunFlags([]string{"-d", "--replicas=256", "shell"})
	_, over := parseRunFlags([]string{"-d", "--replicas=257", "shell"})
	if err != nil || over == nil || !strings.Contains(page, "launches up to 256") {
		t.Error("the replica limit on the page is not the CLI's")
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
