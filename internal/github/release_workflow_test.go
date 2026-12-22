package github

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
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
