package backend

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/ntfy"
)

// BootRendezvous is ntfy with the SSH server started by a terminal in the repository's Grok
// environment instead of by the agent: docs/rendezvous/boot.md. The terminal's command is the same for
// every launch with one key and script, until its date is renewed. Each VM derives its topic from the command's seed and its own agent ID, and starts SSH
// only if the launcher announced that topic, so agents sortie did not start stay closed. The agent
// still gets the ordinary bootstrap, which reuses a running server and covers a VM booted from an older
// environment.
type BootRendezvous struct{ NtfyRendezvous }

func (BootRendezvous) describe() string {
	return "sends the address to my private ntfy.sh topic. My Grok environment may have started this server at boot, and the command then reuses it"
}

const (
	// bootWanted is the announcement a VM looks for on its topic.
	bootWanted = "sortie-wanted"
	// bootTopic stands for the topic in the uploaded script; the VM replaces it.
	bootTopic = ntfy.TopicPrefix + "BOOTTOPIC"
	// maxBootCommand keeps the command under the 4096-byte line limit of the shell Grok types it into:
	// a longer one is cut off and never runs.
	maxBootCommand = 4000
	bootDate       = "20060102"
)

// bootCommandFunc is bootCommand with the public key set.
type bootCommandFunc func(seed string, date time.Time) (string, error)

var bootPattern = regexp.MustCompile(`^export SORTIE_BOOT_SEED=([0-9a-f]{32}) SORTIE_BOOT_DATE=([0-9]{8}); `)

// bootTerminalName identifies the key and script of bootCommand, whatever the seed and date.
func bootTerminalName(bootCommand bootCommandFunc) (string, error) {
	cmd, err := bootCommand(strings.Repeat("0", 32), time.Time{})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(cmd))
	return bootTerminal + "-" + hex.EncodeToString(sum[:4]), nil
}

// parseBoot returns the seed and date of a boot terminal's command.
func parseBoot(command string) (seed string, written time.Time, ok bool) {
	m := bootPattern.FindStringSubmatch(command)
	if m == nil {
		return "", time.Time{}, false
	}
	written, err := time.Parse(bootDate, m[2])
	return m[1], written, err == nil
}

func newBootSeed() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// bootTopicFor derives an agent's topic. The boot script computes the same value with sha256sum.
func bootTopicFor(seed, agent string) string {
	sum := sha256.Sum256([]byte(seed + agent))
	return ntfy.TopicPrefix + hex.EncodeToString(sum[:16])
}

// bootCommand is the environment terminal's command. Grok expands variables in it once before typing it
// into a shell, so it holds none outside the encoded script.
func (b BootRendezvous) bootCommand(seed string, date time.Time, pubkey string) (string, error) {
	key, err := validPubkey(pubkey)
	if err != nil {
		return "", err
	}
	block, err := tailcatBlockValidated(b, bootTopic, key) // also validates Base
	if err != nil {
		return "", err
	}
	// The announcement precedes the launch, so an empty answer is final. VMs share ntfy's rate limit.
	script := `f=/run/agent-store-fuse/self-store-id; i=0
while [ $i -lt 240 ] && [ ! -s $f ]; do sleep 0.25; i=$((i + 1)); done
id=$(cat $f) || exit 0
case $id in bc-*) ;; *) exit 1;; esac
t=` + ntfy.TopicPrefix + `$(printf %s "$SORTIE_BOOT_SEED$id" | sha256sum | cut -c1-32)
i=0; until m=$(curl -fsS -m 10 "` + strings.TrimSuffix(b.Base, "/") + `/$t/raw?poll=1" 2>/dev/null); do i=$((i + 1)); [ $i -lt 5 ] || exit 0; sleep 2; done
printf '%s\n' "$m" | grep -qx ` + bootWanted + ` || exit 0
unset SORTIE_BOOT_SEED SORTIE_BOOT_DATE
sed "s/` + bootTopic + `/$t/g" <<'SORTIE' | bash
` + block + `
SORTIE
`
	var packed bytes.Buffer
	w, err := gzip.NewWriterLevel(&packed, gzip.BestCompression)
	if err != nil {
		return "", err
	}
	if _, err := w.Write([]byte(script)); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	cmd := "export SORTIE_BOOT_SEED=" + seed + " SORTIE_BOOT_DATE=" + date.UTC().Format(bootDate) + "; echo " + base64.StdEncoding.EncodeToString(packed.Bytes()) + " | base64 -d | gunzip | bash"
	if len(cmd) > maxBootCommand {
		return "", fmt.Errorf("the Grok boot command is %d bytes, over the %d a terminal accepts", len(cmd), maxBootCommand)
	}
	return cmd, nil
}
