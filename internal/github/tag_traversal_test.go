package github

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"strings"
	"testing"
)

// A hostile release document must not steer the cache path: tag_name feeds
// filepath.Join(cacheDir, "releases", repo, tag, bin), so "../../evil"
// would escape the release dir and write a 0755 binary outside it.
func TestFetchLatestRejectsTraversalTag(t *testing.T) {
	for _, tag := range []string{"../../evil", "/abs", "..", ".hidden", "-flag", "v1/../../x", "v1\r\nx", "v1 x"} {
		binName := Gauntlet.Binary(tag)
		sumsName := Gauntlet.Checksums(tag)
		content := []byte("evil-binary")
		sum := sha256Hex(content)
		mux := http.NewServeMux()
		mux.HandleFunc("/repos/maci0/gauntlet/releases/latest", func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": tag, "assets": []map[string]string{{"name": binName, "browser_download_url": "https://github.com/dl/" + binName}, {"name": sumsName, "browser_download_url": "https://github.com/dl/" + sumsName}}})
		})
		mux.HandleFunc("/dl/", func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, sumsName) {
				_, _ = w.Write([]byte(sum + "  " + binName + "\n"))
				return
			}
			_, _ = w.Write(content)
		})
		srv := httptest.NewTLSServer(mux)
		c := tlsTestClient(srv, "")
		if _, _, _, err := c.FetchLatest(context.Background(), Gauntlet, t.TempDir()); err == nil || !strings.Contains(err.Error(), "bad release tag") {
			t.Errorf("tag %q: FetchLatest err = %v, want bad release tag refusal", tag, err)
		}
		srv.Close()
	}
	for _, tag := range []string{"v1.2.3", "1.52.1", "v0.34.1", "v1"} {
		if !validReleaseTag(tag) {
			t.Errorf("valid tag %q rejected", tag)
		}
	}
}

func TestFetchReleaseRejectsBadRepoAndEmptySubdomain(t *testing.T) {
	c := New("")
	badAsset := Asset{
		Repo:      "../evil",
		Binary:    func(string) string { return "bin" },
		Checksums: func(string) string { return "sums" },
	}
	if _, _, _, err := c.FetchRelease(t.Context(), badAsset, t.TempDir(), Release{Tag: "v1.0.0"}); err == nil {
		t.Error("FetchRelease accepted traversal Asset.Repo")
	}
	for _, raw := range []string{
		"https://.githubusercontent.com/a",
		"https://..githubusercontent.com/a",
		"https://a..githubusercontent.com/a",
	} {
		u, err := neturl.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := safeParsedDownloadURL(u); err == nil {
			t.Errorf("safeParsedDownloadURL(%q) = nil, want refusal", raw)
		}
	}
}
