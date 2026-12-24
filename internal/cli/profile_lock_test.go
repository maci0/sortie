package cli

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

func TestProfileLockCustom(t *testing.T) {
	dir := t.TempDir()
	script, config := filepath.Join(dir, "worker.sh"), filepath.Join(dir, "sortie.yaml")
	data := []byte("#!/bin/sh\necho original\n")
	if err := os.WriteFile(script, data, 0600); err != nil {
		t.Fatal(err)
	}
	store := session.Store{Dir: dir}
	lockLine, errOut, code := runJSON(t, store, "lock", script)
	want := fmt.Sprintf("%x", sha256.Sum256(append([]byte("custom\x00"), data...)))
	if code != 0 || errOut != "" || lockLine != fmt.Sprintf("profile_lock: %q\n", want) {
		t.Fatalf("lock: exit %d, stdout %q, stderr %q", code, lockLine, errOut)
	}
	content := fmt.Sprintf("services:\n  worker:\n    backend: ssh\n    host: builder\n    profile: %q\n    profile_name: job\n    %s", script, lockLine)
	if err := os.WriteFile(config, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	jobs, err := manifest(config)
	if err != nil {
		t.Fatal(err)
	}
	l := launch{flags: jobs[0].run}
	if err := l.readProfile(); err != nil || string(l.profileScript) != string(data) {
		t.Fatalf("read profile: %v", err)
	}
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho edited\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := manifest(config); err == nil || !strings.Contains(err.Error(), "profile_lock checksum mismatch") {
		t.Fatalf("manifest accepted edited script: %v", err)
	}
	if err := l.readProfile(); err == nil || !strings.Contains(err.Error(), "profile_lock checksum mismatch") {
		t.Fatalf("launch accepted edit after manifest validation: %v", err)
	}
}

func TestProfileLockBuiltIn(t *testing.T) {
	store := session.Store{Dir: t.TempDir()}
	out, errOut, code := runJSON(t, store, "-o", "json", "lock", "paseo")
	var result map[string]string
	if code != 0 || errOut != "" || json.Unmarshal([]byte(out), &result) != nil || len(result) != 1 || len(result["profile_lock"]) != 64 {
		t.Fatalf("lock: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if fields := fieldNames(schemaFor(t, "lock").OutputFields); !slices.Equal(fields, []string{"profile_lock"}) {
		t.Fatalf("lock schema fields: %v", fields)
	}
	bench, err := loadProfileScript("bench", "")
	if err != nil {
		t.Fatal(err)
	}
	if profileDigest("bench", bench) == profileDigest("geekbench", bench) {
		t.Fatal("profiles sharing a script also share a lock")
	}
	for _, tc := range []struct{ name, lock, errorText string }{
		{"paseo", result["profile_lock"], ""},
		{"bench", result["profile_lock"], "checksum mismatch"},
		{"paseo", strings.Repeat("z", 64), "lowercase SHA-256"},
		{"shell", result["profile_lock"], "requires a script profile"},
		{"", result["profile_lock"], "requires a script profile"},
	} {
		f := runFlags{profile: tc.name}
		err := (ServiceExtras{ProfileLock: tc.lock}).prepareEnvironment(&f, true)
		if tc.errorText == "" {
			if err != nil || f.profileLock != tc.lock {
				t.Errorf("profile %q: lock was not applied: %v", tc.name, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), tc.errorText) {
			t.Errorf("profile %q: want %q, got %v", tc.name, tc.errorText, err)
		}
	}
	if _, _, code := runJSON(t, store, "lock", "shell"); code != 2 {
		t.Errorf("lock shell: exit %d, want 2", code)
	}
}
