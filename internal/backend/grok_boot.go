package backend

import (
	"bytes"
	"compress/gzip"
	"context"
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

// BootRendezvous is TailcatRendezvous with the SSH server started by a terminal in the repository's Grok
// environment instead of by the agent: docs/rendezvous/boot.md. The terminal's command is the same for
// every launch with one key and script, until its date is renewed. Each VM derives a topic from the command's
// seed and its own agent ID, and opens a gate at the address that belongs to the topic (bootGateAddr). It starts SSH
// only after the launcher told the gate where to report, so agents sortie did not start stay closed. The
// agent still gets the ordinary bootstrap, which reuses a running server and covers a VM booted from an
// older environment.
type BootRendezvous struct {
	*TailcatRendezvous
	gate string             // the VM's gate; "" without a boot terminal
	stop context.CancelFunc // ends the announcement
	// announce tells the VM behind gate where to report; nil uses tailcat. Tests set a local one.
	announce func(ctx context.Context, gate, listener string)
}

func (*BootRendezvous) describe() string {
	return "reports the address straight to my machine over tailcat. My Grok environment may have started this server at boot, and the command then reuses it"
}

// open also starts to announce the launch to the VM, which boots after it.
func (b *BootRendezvous) open(ctx context.Context) error {
	if err := b.TailcatRendezvous.open(ctx); err != nil {
		return err
	}
	if b.gate != "" {
		announce := b.announce
		if announce == nil {
			announce = announceTailcat
		}
		ctx, b.stop = context.WithCancel(ctx)
		b.conns.Go(func() { announce(ctx, b.gate, b.ln.address()) })
	}
	return nil
}

func (b *BootRendezvous) close() {
	if b.stop != nil {
		b.stop()
	}
	b.TailcatRendezvous.close()
}

const (
	// bootTopic and bootListener stand for the topic and the launcher's address in the uploaded script.
	// The VM replaces them.
	bootTopic    = ntfy.TopicPrefix + "BOOTTOPIC"
	bootListener = "tcBOOTLISTENERBOOTLISTENERBOOTLISTENERBOOTLISTENER"
	// maxBootCommand keeps the command under the 4096-byte line limit of the shell Grok types it into:
	// a longer one is cut off and never runs.
	maxBootCommand = 4000
	bootDate       = "20060102"
)

// bootBlock is the bootstrap of a VM that takes the launcher's address from its gate.
type bootBlock struct{ *BootRendezvous }

func (bootBlock) postCmd(_, addr string) (string, error) { return reportCmd(bootListener, addr) }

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
func (b *BootRendezvous) bootCommand(seed string, date time.Time, pubkey string) (string, error) {
	key, err := validPubkey(pubkey)
	if err != nil {
		return "", err
	}
	block, err := tailcatBlockValidated(bootBlock{b}, bootTopic, key)
	if err != nil {
		return "", err
	}
	// The launcher dials from before the launch until the VM answers, so a VM nobody dialled within a
	// minute is not its own. gate.sh runs once per connection and gets it as its input and output. The
	// terminal can start before the network, where the download fails and tailcat exits, so both are retried.
	script := `f=/run/agent-store-fuse/self-store-id; i=0
while [ $i -lt 240 ] && [ ! -s $f ]; do sleep 0.25; i=$((i + 1)); done
id=$(cat $f) || exit 0
case $id in bc-*) ;; *) exit 1;; esac
t=` + ntfy.TopicPrefix + `$(printf %s "$SORTIE_BOOT_SEED$id" | sha256sum | cut -c1-32)
unset SORTIE_BOOT_SEED SORTIE_BOOT_DATE
h() { printf %s "$1$t" | sha256sum | cut -c1-64; }
d=$(mktemp -d) && cd "$d" || exit 1
trap 'kill $g 2>/dev/null; rm -rf "$d"' EXIT
i=0; until ` + fetchCmd(tailcatURL(), "tc.tgz") + ` && echo "` + tailcatSHA256 + `  tc.tgz" | sha256sum -c - && tar -xzf tc.tgz tailcat; do i=$((i + 1)); [ $i -lt 5 ] || exit 1; sleep 2; done
printf '` + bootGateKeyFormat + `' "$(h gate-key:)" "$(h gate-psk:)" > gate.json
cat > gate.sh <<'GATE'
read -r a; printf '%s\n' "$a" | grep -xE 'tc[A-Za-z0-9_-]{40,}' > $$ && mv $$ wanted && echo ok
GATE
i=0; while [ $i -lt 240 ] && [ ! -s wanted ]; do
kill -0 $g 2>/dev/null || { ./tailcat serve --key="$d/gate.json" exec -- sh gate.sh >/dev/null 2>&1 & g=$!; }
sleep 0.25; i=$((i + 1)); done
a=$(cat wanted) || exit 0
sed "s/` + bootTopic + `/$t/g; s/` + bootListener + `/$a/g" <<'SORTIE' | bash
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
