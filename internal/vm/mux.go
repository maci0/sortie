package vm

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/maci0/sortie/internal/textbound"
)

const (
	muxMaxLine       = 16 << 10
	muxMaxConns      = 64
	muxMaxClients    = 128
	muxKnownHostsCap = 4 << 20
)

// muxHeaderTimeout bounds reading/writing the single-line mux control framing
// and the local Unix-socket SSH handshake. Var so tests can shrink it.
var muxHeaderTimeout = 10 * time.Second

var (
	muxMu         sync.Mutex
	muxSocketPath string
)

// SetMuxSocket sets the local SSH multiplexer socket path; empty disables mux.
func SetMuxSocket(path string) {
	muxMu.Lock()
	muxSocketPath = path
	muxMu.Unlock()
}

func muxSocket() string {
	muxMu.Lock()
	defer muxMu.Unlock()
	return muxSocketPath
}

// MuxSocketErr rejects relative SORTIE_MUX paths ("", "off", and "0" are allowed).
func MuxSocketErr(raw string) error {
	p := strings.Trim(raw, " \t\r\n")
	if p == "" || p == "off" || p == "0" {
		return nil
	}
	if !filepath.IsAbs(p) {
		return errors.New("path in $SORTIE_MUX is relative (set an absolute path, 'off', or unset it)")
	}
	return nil
}

// MuxSocket resolves the mux socket path from SORTIE_MUX, XDG_RUNTIME_DIR, or stateDir.
func MuxSocket(runtimeDir, stateDir string) (string, error) {
	raw := strings.Trim(os.Getenv("SORTIE_MUX"), " \t\r\n")
	if raw == "off" || raw == "0" {
		return "", nil
	}
	if raw != "" {
		if err := MuxSocketErr(raw); err != nil {
			return "", err
		}
		return raw, nil
	}
	if filepath.IsAbs(runtimeDir) {
		return filepath.Join(runtimeDir, "sortie", "mux.sock"), nil
	}
	return filepath.Join(stateDir, "mux", "mux.sock"), nil
}

// MuxConnInfo describes one pooled connection held by the local mux daemon.
type MuxConnInfo struct {
	ID          string `json:"id"`
	Addr        string `json:"addr"`
	Transport   string `json:"transport"`
	Users       int    `json:"users"`
	IdleSeconds int64  `json:"idle_seconds"`
}

type muxRequest struct {
	Op       string `json:"op"`
	Conn     Conn   `json:"conn"`
	AuthFP   string `json:"auth_fp,omitempty"`
	Attempts int    `json:"attempts,omitempty"`
	Probe    bool   `json:"probe,omitempty"`
}

type muxResponse struct {
	OK          bool          `json:"ok"`
	Error       string        `json:"error,omitempty"`
	Permanent   bool          `json:"permanent,omitempty"`
	Fallback    bool          `json:"fallback,omitempty"`
	HostKey     string        `json:"host_key,omitempty"`
	Connections []MuxConnInfo `json:"connections,omitempty"`
}

// authFingerprint binds a pooled mux connection to the caller's exact local
// signing keys and host-key verification material.
func authFingerprint(ctx context.Context, s Conn) (string, error) {
	switch s.Transport {
	case transportTailcat, "":
		signer, err := fileKeySigner()
		if err != nil {
			return "", err
		}
		return authFingerprintFrom(s, []ssh.Signer{signer}, nil)
	case transportSSH:
		signers, done, err := sshSigners(ctx)
		if err != nil {
			return "", err
		}
		defer done()
		var kh []byte
		if s.HostKey == "" {
			kh, err = readKnownHosts()
			if err != nil {
				return "", err
			}
		}
		return authFingerprintFrom(s, signers, kh)
	default:
		return "", errors.New("unknown transport")
	}
}

func readKnownHosts() ([]byte, error) {
	home, err := textbound.HomeDir()
	if err != nil {
		return nil, err
	}
	f, err := textbound.OpenNoFollowRegular(filepath.Join(home, ".ssh", "known_hosts"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, muxKnownHostsCap))
}

func authFingerprintFrom(s Conn, signers []ssh.Signer, knownHostsBytes []byte) (string, error) {
	h := sha256.New()
	switch s.Transport {
	case transportTailcat, "":
		if len(signers) == 0 {
			return "", errors.New("no usable SSH key")
		}
		_, _ = io.WriteString(h, "tailcat\x00")
		_, _ = h.Write(signers[0].PublicKey().Marshal())
	case transportSSH:
		keys := make([]string, 0, len(signers))
		for _, sg := range signers {
			keys = append(keys, base64.StdEncoding.EncodeToString(sg.PublicKey().Marshal()))
		}
		slices.Sort(keys)
		_, _ = io.WriteString(h, "ssh\x00"+strings.Join(keys, ",")+"\x00")
		if s.HostKey != "" {
			_, _ = io.WriteString(h, "pin:"+s.HostKey)
		} else {
			_, _ = h.Write(knownHostsBytes)
		}
	default:
		return "", errors.New("unknown transport")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ErrMuxNotRunning reports that no mux daemon is listening on the socket.
var ErrMuxNotRunning = errors.New("SSH mux daemon is not running")
