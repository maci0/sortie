package vm

import (
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/textbound"
)

func TestKeyPathTrim(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	t.Setenv("SORTIE_SSH_KEY", "  /keys/id  ")
	if got := KeyPath(); got != "/keys/id" {
		t.Errorf("KeyPath() = %q, want trimmed", got)
	}
	t.Setenv("SORTIE_SSH_KEY", "   ")
	if got := KeyPath(); got != "/home/u/.ssh/id_ed25519" {
		t.Errorf("blank SORTIE_SSH_KEY: KeyPath() = %q, want default", got)
	}
}

func TestAuthReportsAgentOnly(t *testing.T) {
	// A usable ssh-agent with no key file must not fail with "no usable SSH key".
	t.Setenv("HOME", "/home/u")
	t.Setenv("SORTIE_SSH_KEY", "/nonexistent/key")
	t.Setenv("SSH_AUTH_SOCK", "/nonexistent/sock")
	_, _, err := auth(t.Context())
	if err == nil || !strings.Contains(err.Error(), "no usable SSH key") {
		t.Errorf("auth() err = %v", err)
	}
}

func TestKeyPathErr(t *testing.T) {
	// No home and no explicit key means no default key: refuse instead
	// of anchoring under the temp dir (a planted key there would be
	// authorized). An explicit absolute key needs no home.
	t.Setenv("SORTIE_SSH_KEY", "")
	t.Setenv("HOME", "")
	if _, herr := textbound.HomeDir(); herr != nil {
		if err := KeyPathErr(); err == nil || !strings.Contains(err.Error(), "no home directory") {
			t.Errorf("KeyPathErr(no home) = %v, want no-home refusal", err)
		}
		t.Setenv("SORTIE_SSH_KEY", "/keys/id")
		if err := KeyPathErr(); err != nil {
			t.Errorf("KeyPathErr(no home, explicit key) = %v, want nil", err)
		}
	}
	t.Setenv("HOME", "/home/u")
	t.Setenv("SORTIE_SSH_KEY", "relkey")
	if err := KeyPathErr(); err == nil || !strings.Contains(err.Error(), "relative") {
		t.Errorf("KeyPathErr(relative) = %v, want relative refusal", err)
	}
	t.Setenv("SORTIE_SSH_KEY", "  /keys/id  ")
	if err := KeyPathErr(); err != nil {
		t.Errorf("KeyPathErr(padded abs) = %v, want nil", err)
	}
	t.Setenv("SORTIE_SSH_KEY", "   ")
	if err := KeyPathErr(); err != nil {
		t.Errorf("KeyPathErr(blank) = %v, want nil (unset)", err)
	}
}

func TestHasBadTermChars(t *testing.T) {
	for _, good := range []string{"xterm-256color", "screen-256color", "tmux-256color", "rxvt-unicode-256color"} {
		if hasBadTermChars(good) {
			t.Errorf("hasBadTermChars(%q) = true, want false", good)
		}
	}
	for _, bad := range []string{"xterm\t256", "xterm\x00", "x\x7f", "\xc3\x28", "vt\u00a0100", "xterm\u3000256", "xterm\u0085", "xterm\u200bfoo"} {
		if !hasBadTermChars(bad) {
			t.Errorf("hasBadTermChars(%q) = false, want true", bad)
		}
	}
}

func TestAgentSockErr(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "rel.sock")
	if err := AgentSockErr(); err == nil || !strings.Contains(err.Error(), "relative") {
		t.Errorf("AgentSockErr(relative) = %v, want relative refusal", err)
	}
	t.Setenv("SSH_AUTH_SOCK", "  /run/agent.sock  ")
	if err := AgentSockErr(); err != nil {
		t.Errorf("AgentSockErr(padded abs) = %v, want nil", err)
	}
	t.Setenv("SSH_AUTH_SOCK", "   ")
	if err := AgentSockErr(); err != nil {
		t.Errorf("AgentSockErr(blank) = %v, want nil (unset)", err)
	}
}

func TestAuthRefusesRelativeAgentSock(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SORTIE_SSH_KEY", "/nonexistent/key")
	t.Setenv("SSH_AUTH_SOCK", "relative/sock")
	_, _, err := auth(t.Context())
	if err == nil || !strings.Contains(err.Error(), "SSH_AUTH_SOCK is relative") {
		t.Errorf("auth(relative sock) err = %v, want relative refusal naming SSH_AUTH_SOCK", err)
	}
}

func TestKeyReadsRefuseRelativeKeyPath(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SORTIE_SSH_KEY", "relkey")
	t.Setenv("SSH_AUTH_SOCK", "")
	if _, err := FileKeyPubAndErr(); err == nil || !strings.Contains(err.Error(), "SORTIE_SSH_KEY is relative") {
		t.Errorf("FileKeyPubAndErr(relative) = %v, want relative refusal naming SORTIE_SSH_KEY", err)
	}
	if _, _, err := auth(t.Context()); err == nil || !strings.Contains(err.Error(), "SORTIE_SSH_KEY is relative") {
		t.Errorf("auth(relative) = %v, want relative refusal naming SORTIE_SSH_KEY", err)
	}
	if _, _, err := authFor(t.Context(), ""); err == nil || !strings.Contains(err.Error(), "SORTIE_SSH_KEY is relative") {
		t.Errorf("authFor(cloud, relative) = %v, want relative refusal naming SORTIE_SSH_KEY", err)
	}
}
