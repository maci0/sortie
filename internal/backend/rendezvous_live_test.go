//go:build linux

package backend

import (
	"context"
	"crypto/ed25519"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
	"golang.org/x/crypto/ssh"

	"github.com/maci0/sortie/internal/ntfy"
)

// Runs the VM's scripts on this host with the real tailcat, over its public relays. scripts/e2e/rendezvous.sh
// sets the variable: the test downloads tailcat and needs the Internet.
func TestTailcatRendezvousLive(t *testing.T) {
	if os.Getenv("SORTIE_E2E_RENDEZVOUS") == "" {
		t.Skip("run scripts/e2e/rendezvous.sh")
	}
	_, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	pubkey := string(ssh.MarshalAuthorizedKey(signer.PublicKey()))
	for _, boot := range []bool{false, true} {
		name := map[bool]string{false: "agent", true: "boot"}[boot]
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
			defer cancel()
			dir := t.TempDir()
			rv := &BootRendezvous{TailcatRendezvous: &TailcatRendezvous{Timing: ntfy.Default()}}
			topic, script := bootTopicFor(bootTestSeed, bootTestID+dir), ""
			if boot {
				if err := os.WriteFile(filepath.Join(dir, "id"), []byte(bootTestID+dir), 0o600); err != nil {
					t.Fatal(err)
				}
				rv.agent, rv.topic = bootTestID+dir, topic
				rv.write = func(_ context.Context, _, path, content string) error {
					return os.WriteFile(strings.Replace(path, "/tmp/", dir+"/", 1), []byte(content), 0o600)
				}
				cmd, err := rv.bootCommand(bootTestSeed, bootTestDate, pubkey)
				if err != nil {
					t.Fatal(err)
				}
				unpack, _ := strings.CutSuffix(cmd, " | bash")
				b, err := exec.CommandContext(ctx, "bash", "-c", unpack).Output()
				if err != nil {
					t.Fatal(err)
				}
				script = "SORTIE_BOOT_SEED=" + bootTestSeed + "\n" + string(b)
			}
			start := time.Now()
			if err := rv.open(ctx); err != nil {
				t.Fatal(err)
			}
			defer rv.close()
			t.Logf("listening after %s", time.Since(start).Round(time.Millisecond))
			if !boot {
				key, err := validPubkey(pubkey)
				if err != nil {
					t.Fatal(err)
				}
				if script, err = tailcatBlockValidated(rv, topic, key); err != nil {
					t.Fatal(err)
				}
			}
			run := exec.CommandContext(ctx, "bash")
			run.Stdin = strings.NewReader(strings.NewReplacer("/tmp/", dir+"/", "/run/agent-store-fuse/self-store-id", dir+"/id").Replace(script))
			run.Env = append(os.Environ(), "HOME="+dir, "TMPDIR="+dir)
			t.Cleanup(func() { // the server outlives its script, as on a VM
				pids, _ := filepath.Glob(filepath.Join(dir, "sortie-tailcat-*.current", "tc.pid"))
				for _, f := range pids {
					b, _ := os.ReadFile(f)
					_ = exec.Command("kill", "-TERM", "-"+strings.TrimSpace(string(b))).Run()
				}
			})
			done := make(chan error, 1)
			start = time.Now()
			go func() {
				out, err := run.CombinedOutput()
				if err != nil {
					t.Logf("%s", out)
				}
				done <- err
			}()
			addr, err := rv.WaitAddress(ctx, "", 45*time.Second, func() error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("address after %s", time.Since(start).Round(time.Millisecond))
			rv.close()
			// The script ends well only if the launcher confirmed the report.
			if err := <-done; err != nil {
				t.Fatalf("VM script: %v", err)
			}
			c := tailcat.NewClient(tailcat.Addr(addr))
			c.Logf = quietLog
			defer c.Close()
			conn, err := c.DialTCPPort(ctx, 22)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			sc, chans, reqs, err := ssh.NewClientConn(conn, "", &ssh.ClientConfig{Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyCallback: ssh.InsecureIgnoreHostKey()})
			if err != nil {
				t.Fatal(err)
			}
			client := ssh.NewClient(sc, chans, reqs)
			defer client.Close()
			session, err := client.NewSession()
			if err != nil {
				t.Fatal(err)
			}
			if out, err := session.Output("echo $((6 * 7))"); err != nil || strings.TrimSpace(string(out)) != "42" {
				t.Errorf("command over SSH = %q, %v", out, err)
			}
		})
	}
}
