package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestHealthCommandReadiness(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires sh")
	}
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for name, source := range map[string]string{
		"tmux": "echo 10",
		"ps":   `printf '%s\n' '10 1 Ss launch.sh' '20 10 S paseo-bun' '30 1 S nomad' '40 10 Z blender'`,
		"ss":   `echo 'LISTEN 0 128 127.0.0.1:7777 0.0.0.0:* users:(("paseo-bun",pid=20,fd=4))'`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+source+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	probe := func(profile, want string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "sh", "-c", healthCommand, "sh", dir, "=sortie-id", profile, "", "sortie-id")
		raw, err := cmd.CombinedOutput()
		if err != nil || string(raw) != want+"\n" {
			t.Fatalf("%s readiness: %q, %v; want %q", profile, raw, err, want)
		}
	}
	probe("paseo", "ready loopback")
	probe("nomad", "starting process")
	probe("blender", "starting process")
	if err := os.WriteFile(filepath.Join(dir, "exit-code"), []byte("17\n"), 0600); err != nil {
		t.Fatal(err)
	}
	probe("paseo", "exited 17")
}

// Driven against a real tmux server on a private socket: a stub accepts any target.
func TestHealthFindsPane(t *testing.T) {
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux not installed")
	}
	a, s, _ := streamCmdFixture(t)
	s.Profile = "custom"
	dir, err := os.MkdirTemp("", "tmx") // short: a socket path is limited to about 100 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	stub := "#!/bin/sh\nexec " + tmux + " -f /dev/null -S " + filepath.Join(dir, "s") + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	pane, err := exec.Command(filepath.Join(dir, "tmux"), "new-session", "-d", "-P", "-F", "#{pane_pid}", "-s", "sortie-"+s.ID, "sleep 60").Output()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = exec.Command(filepath.Join(dir, "tmux"), "kill-server").Run() })
	if err := a.streamCmd(t.Context(), s, "mkdir -p "+qSessionDir(s)+" && echo "+strings.TrimSpace(string(pane))+" > "+qSessionDir(s)+"/profile.pid"); err != nil {
		t.Fatal(err)
	}
	if h, err := probeHealthWith(t.Context(), s, nil); err != nil || h.Status != "ready" || h.Check != "process" {
		t.Errorf("running profile: %+v, %v", h, err)
	}
}

func TestHealthAndInspectJSON(t *testing.T) {
	a, s, out := streamCmdFixture(t)
	s.Profile = "bench"
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	dir := qSessionDir(s)
	if err := a.streamCmd(t.Context(), s, "mkdir -p "+dir+" && echo 0 > "+dir+"/exit-code"); err != nil {
		t.Fatal(err)
	}
	a.json = true
	if err := a.dispatch(t.Context(), []string{"health", s.ID}); err != nil {
		t.Fatal(err)
	}
	var h healthResult
	if err := json.Unmarshal(out.Bytes(), &h); err != nil || h.Status != "succeeded" || h.ExitCode == nil || *h.ExitCode != 0 {
		t.Fatalf("health: %s, %v", out, err)
	}
	for _, cmd := range []string{"status", "inspect"} {
		out.Reset()
		if err := a.dispatch(t.Context(), []string{cmd, s.ID}); err != nil {
			t.Fatal(err)
		}
		var data struct {
			Run       string     `json:"run"`
			Inventory *inventory `json:"inventory"`
		}
		if err := json.Unmarshal(out.Bytes(), &data); err != nil || data.Run != "exited 0" || (data.Inventory != nil) != (cmd == "inspect") {
			t.Fatalf("%s: %s, %v", cmd, out, err)
		}
		if data.Inventory != nil && (data.Inventory.OS == nil || data.Inventory.Arch == nil) {
			t.Fatalf("missing OS inventory: %s", out)
		}
	}
}

func TestInventoryPartialOutput(t *testing.T) {
	i := parseInventory("Darwin\narm64\n12\n\n4096\nend\n")
	if i.MemoryTotalKiB != nil || i.LogicalCPUs == nil || *i.LogicalCPUs != 12 || i.DiskTotalKiB == nil || *i.DiskTotalKiB != 4096 {
		t.Fatalf("unexpected inventory: %+v", i)
	}
}
