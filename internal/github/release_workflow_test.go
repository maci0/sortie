package github

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// TestReleaseWorkflowPublishOrdering pins the failure-path ordering in
// .github/workflows/release.yml's Publish step: the release stays a draft
// from the first mutating call until the uploaded asset set is read back
// and verified. Editing title/notes before the upload, or clobbering live
// assets on an already-published rerun (`gh release upload --clobber`
// deletes each asset before re-uploading it), lets a mid-upload failure
// leave `update` reading new notes over a torn asset set. It also pins the
// upload to the explicit asset list: a directory glob uploads the SBOM
// twice and ships any stray file in the directory.
//
// The workflow file is the artifact under test (CI wiring, not a Go API), so
// this reads it relative to this source file. Assertions run on the Publish
// step's code lines only (comment lines stripped: the header comment names
// the upload command, and explanatory comments quote the old glob).
func TestReleaseWorkflowPublishOrdering(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	path := filepath.Join(filepath.Dir(thisFile), "..", "..", ".github", "workflows", "release.yml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read release workflow: %v", err)
	}
	ci := strings.Index(string(data), "name: Publish")
	if ci < 0 {
		t.Fatal("release workflow has no Publish step")
	}
	var code []string
	for ln := range strings.SplitSeq(string(data)[ci:], "\n") {
		if s := strings.TrimSpace(ln); s != "" && !strings.HasPrefix(s, "#") {
			code = append(code, ln)
		}
	}
	y := strings.Join(code, "\n")

	upload := strings.Index(y, "gh release upload")
	if upload < 0 {
		t.Fatal("Publish step has no gh release upload")
	}
	hide := y[:upload]
	if !strings.Contains(hide, "--draft=true") {
		t.Error("no pre-upload call hides an already-published release (expected an edit setting --draft=true before the upload)")
	}
	if strings.Contains(hide, "--notes-file") && !strings.Contains(hide[upload-1:], "--draft=false") {
		// Notes may be written by the create call (invisible draft) or the
		// final undrafting edit, never by an edit before the upload.
		if i := strings.Index(hide, "gh release edit"); i >= 0 && strings.Contains(hide[i:], "--notes-file") {
			t.Error("notes are edited before the upload while an already-published release may be live; notes must be written after the verified upload")
		}
	}

	after := y[upload:]
	readback := strings.Index(after, "--json assets")
	if readback < 0 {
		t.Error("published asset set is never read back before undrafting")
	}
	undraft := strings.Index(after, "--draft=false")
	if undraft < 0 {
		t.Error("release is never undrafted after the upload")
	}
	if readback >= 0 && undraft >= 0 && readback > undraft {
		t.Error("asset read-back happens after undrafting; a dropped or renamed asset would publish unseen")
	}

	// The explicit asset variable, not a directory glob: the glob double-ships
	// the SBOM and any stray file.
	upLine := after[:strings.Index(after, "\n")]
	if strings.Contains(upLine, "*") {
		t.Errorf("release upload line still globs: %s", strings.TrimSpace(upLine))
	}
	for _, want := range []string{
		"sortie_${v}_linux_amd64", "sortie_${v}_linux_arm64",
		"sortie_${v}_darwin_amd64", "sortie_${v}_darwin_arm64",
		"dist/checksums.txt", "dist/LICENSE", "dist/THIRD-PARTY-LICENSES.txt",
		"sortie_${v}.cdx.json",
	} {
		if !strings.Contains(y, want) {
			t.Errorf("explicit asset list misses %q", want)
		}
	}
}

// runPublish runs the release workflow's Publish step for tag against a stub gh, controlled by GH_*
// in env, and returns the stub's calls.
func runPublish(t *testing.T, tag string, env ...string) (calls []string, out []byte, err error) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the release job runs on Linux")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not on PATH")
	}
	data, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []struct{ Name, Run string }
		}
	}
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatal(err)
	}
	var script string
	for _, st := range wf.Jobs["release"].Steps {
		if st.Name == "Publish" {
			script = st.Run
		}
	}
	if script == "" {
		t.Fatal("release workflow has no Publish script")
	}
	dir, bin := t.TempDir(), t.TempDir()
	v := strings.TrimPrefix(tag, "v")
	names := []string{"checksums.txt", "LICENSE", "THIRD-PARTY-LICENSES.txt", "sortie_" + v + ".cdx.json",
		"sortie_" + v + "_linux_amd64", "sortie_" + v + "_linux_arm64", "sortie_" + v + "_darwin_amd64", "sortie_" + v + "_darwin_arm64"}
	if err := os.Mkdir(filepath.Join(dir, "dist"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, "dist", n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	stub := `#!/bin/sh
printf '%s\n' "$*" >>"$GH_LOG"
case "$*" in
  *"--json assets"*) printf '%s\n' "$GH_ASSETS" ;;
  "release view "*)
    if [ -n "$GH_VIEW_ERR" ]; then echo "$GH_VIEW_ERR" >&2; exit 1; fi
    echo "$GH_DRAFT" ;;
  "release list "*) if [ -n "$GH_PUBLISHED" ]; then printf '%b\n' "$GH_PUBLISHED"; fi ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(bin, "log")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, bash, "-e", "-c", script)
	c.Dir = dir
	c.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "GITHUB_REF_NAME="+tag,
		"GH_LOG="+log, "GH_ASSETS="+strings.Join(names, "\n"), "GH_VIEW_ERR=", "GH_DRAFT=true", "GH_PUBLISHED=")
	c.Env = append(c.Env, env...)
	out, err = c.CombinedOutput()
	logged, rerr := os.ReadFile(log)
	if rerr != nil {
		t.Fatal(rerr)
	}
	return strings.Split(strings.TrimSpace(string(logged)), "\n"), out, err
}

// TestReleaseWorkflowLatest runs the Publish step against a stub gh. GitHub marks a newly published
// release as latest by default, so finishing or rerunning an older tag would move releases/latest,
// which `update` reads, back to it.
func TestReleaseWorkflowLatest(t *testing.T) {
	for _, tc := range []struct {
		name, tag, isDraft, published, want string
	}{
		{"newest", "v0.10.0", "true", "v0.9.0\nv0.8.1", "--latest=true"},
		{"first", "v0.1.0", "true", "", "--latest=true"},
		{"rerun of the newest", "v0.10.0", "false", "v0.9.0", "--latest=true"},
		{"rerun of an older tag", "v0.9.0", "false", "v0.10.0\nv0.8.1", "--latest=false"},
		{"late older draft", "v0.9.0", "true", "v0.8.1\nv0.10.0", "--latest=false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, out, err := runPublish(t, tc.tag, "GH_DRAFT="+tc.isDraft, "GH_PUBLISHED="+tc.published)
			if err != nil {
				t.Fatalf("Publish: %v\n%s", err, out)
			}
			if last := calls[len(calls)-1]; !strings.Contains(last, "--draft=false") || !strings.Contains(last, tc.want) {
				t.Errorf("last gh call = %q, want it to publish with %s", last, tc.want)
			}
		})
	}
}

// TestReleaseWorkflowViewFailure: only a missing release may be created. A failed lookup of a published
// one also created a second draft, and the upload then replaced the live assets one by one.
func TestReleaseWorkflowViewFailure(t *testing.T) {
	calls, out, err := runPublish(t, "v0.10.0", "GH_VIEW_ERR=release not found")
	if err != nil || !slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, "release create v0.10.0 ") }) {
		t.Errorf("missing release: %v, calls %q\n%s", err, calls, out)
	}
	calls, out, err = runPublish(t, "v0.10.0", "GH_VIEW_ERR=HTTP 502: Bad Gateway")
	if err == nil || len(calls) != 1 || !strings.Contains(string(out), "HTTP 502") {
		t.Errorf("failed lookup: %v, calls %q, want a failure after one call that names the cause\n%s", err, calls, out)
	}
}
