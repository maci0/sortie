package github

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A release document without tag_name (renamed field, proxy rewrite) must
// fail with a contract error, not derive asset names from "" and a cache
// path under releases/<repo>//. An unrelated asset on an untrusted host
// must not fail a fetch that never follows it.
func TestFetchLatestMissingTagAndUnrelatedAsset(t *testing.T) {
	tag := "v1.0.0"
	binName := Gauntlet.Binary(tag)
	sumsName := Gauntlet.Checksums(tag)
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/maci0/gauntlet/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": tag,
			"assets": []map[string]string{
				{"name": "unrelated.exe", "browser_download_url": "https://evil.example/unrelated.exe"},
				{"name": binName, "browser_download_url": "https://github.com/dl/" + binName},
				{"name": sumsName, "browser_download_url": "https://github.com/dl/" + sumsName},
			},
		})
	})
	mux.HandleFunc("/dl/"+binName, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("bin")) })
	mux.HandleFunc("/dl/"+sumsName, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(sha256Hex([]byte("bin")) + "  " + binName + "\n"))
	})
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	c := tlsTestClient(srv, "")
	if _, gotTag, _, err := c.FetchLatest(context.Background(), Gauntlet, t.TempDir()); err != nil || gotTag != tag {
		t.Errorf("FetchLatest with untrusted unrelated asset = tag %q, err %v; want %q, nil", gotTag, err, tag)
	}

	noTag := http.NewServeMux()
	noTag.HandleFunc("/repos/maci0/gauntlet/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"assets": []map[string]string{}})
	})
	noTag.HandleFunc("/repos/maci0/zos/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"name": "x"})
	})
	srv2 := httptest.NewTLSServer(noTag)
	defer srv2.Close()
	c2 := tlsTestClient(srv2, "")
	if _, _, _, err := c2.FetchLatest(context.Background(), Gauntlet, t.TempDir()); err == nil || !strings.Contains(err.Error(), "tag_name") {
		t.Errorf("FetchLatest without tag_name err = %v, want tag_name", err)
	}
	if _, err := c2.LatestRelease(context.Background(), "maci0/zos"); err == nil || !strings.Contains(err.Error(), "tag_name") {
		t.Errorf("LatestRelease without tag_name err = %v, want tag_name", err)
	}
}

// api() sends the pinned REST version, and a JSON Content-Type only with a
// body.
func TestAPIRequestHeaders(t *testing.T) {
	var gotVersion, gotCTPost, gotCTGet string
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/o/r/keys", func(w http.ResponseWriter, r *http.Request) {
		gotVersion = r.Header.Get("X-GitHub-Api-Version")
		switch r.Method {
		case http.MethodGet:
			gotCTGet = r.Header.Get("Content-Type")
			_ = json.NewEncoder(w).Encode([]deployKey{})
		case http.MethodPost:
			gotCTPost = r.Header.Get("Content-Type")
			_ = json.NewEncoder(w).Encode(map[string]int64{"id": 7})
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := testClient(t, srv.Config.Handler)
	if _, err := c.AddDeployKey(context.Background(), "o/r", "t", "ssh-ed25519 AAAA"); err != nil {
		t.Fatal(err)
	}
	if gotVersion != "2022-11-28" {
		t.Errorf("X-GitHub-Api-Version = %q, want pinned 2022-11-28", gotVersion)
	}
	if gotCTPost != "application/json" {
		t.Errorf("POST Content-Type = %q, want application/json", gotCTPost)
	}
	if gotCTGet != "" {
		t.Errorf("GET Content-Type = %q, want empty", gotCTGet)
	}
}
