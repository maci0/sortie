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
	"github.com/maci0/sortie/internal/retry"
)

// BootRendezvous is TailcatRendezvous with the SSH server started by a terminal in the repository's Grok
// environment instead of by the agent: docs/rendezvous/boot.md. The terminal's command is the same for
// every launch with one key and script, until its date is renewed. Each VM derives a topic from the command's
// seed and its own agent ID. It starts SSH only once the launcher wrote bootNotePath for the topic through
// Grok's API, so agents sortie did not start stay closed. The agent still gets the ordinary bootstrap, which
// reuses a running server and covers a VM booted from an older environment or an API that refuses the file.
type BootRendezvous struct {
	*TailcatRendezvous
	agent, topic string             // the VM to announce the launch to; "" without a boot terminal
	stop         context.CancelFunc // ends the announcement
	// write writes a file on the agent's VM; nil uses Grok's API. Tests set a local one.
	write func(ctx context.Context, agent, path, content string) error
}

func (*BootRendezvous) describe() string {
	return "reports the address straight to my machine over tailcat. My Grok environment may have started this server at boot, and the command then reuses it"
}

// open also starts to announce the launch to the VM, which boots after it.
func (b *BootRendezvous) open(ctx context.Context) error {
	if err := b.TailcatRendezvous.open(ctx); err != nil {
		return err
	}
	if b.agent != "" {
		ctx, b.stop = context.WithCancel(ctx)
		b.conns.Go(func() { b.announce(ctx) })
	}
	return nil
}

// bootNotePath is the file that tells the boot terminal of topic's VM where to report.
func bootNotePath(topic string) string { return "/tmp/" + topic + ".listener" }

// announce writes the listener's address to the VM. It retries until the VM has booted, or ctx ends. It gives
// up if the API refuses, since the agent starts SSH then.
func (b *BootRendezvous) announce(ctx context.Context) {
	write := b.write
	if write == nil {
		write = writeMachineFile
	}
	started := time.Now()
	for ctx.Err() == nil {
		err := write(ctx, b.agent, bootNotePath(b.topic), b.ln.address()+"\n")
		if err == nil || machineRefused(err) {
			return
		}
		pause := bootNoteEvery
		if time.Since(started) > bootLogPatience {
			pause = bootLogSlow
		}
		if retry.Sleep(ctx, pause) != nil {
			return
		}
	}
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
	// bootNoteEvery is the pause between two attempts to write the note to a VM that has not booted.
	bootNoteEvery = 500 * time.Millisecond
)

// bootBlock is the bootstrap of a VM that takes the launcher's address from its note.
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
	// The launcher writes the note as soon as the VM takes files, so a VM without one after two minutes is
	// not its own. The note ends in a newline, so read fails on half of one. The terminal can start before
	// the network, hence the retries.
	script := `f=/run/agent-store-fuse/self-store-id; i=0
while [ $i -lt 240 ] && [ ! -s $f ]; do sleep 0.25; i=$((i + 1)); done
id=$(cat $f) || exit 0
case $id in bc-*) ;; *) exit 1;; esac
t=` + ntfy.TopicPrefix + `$(printf %s "$SORTIE_BOOT_SEED$id" | sha256sum | cut -c1-32)
unset SORTIE_BOOT_SEED SORTIE_BOOT_DATE
i=0; until read -r a 2>/dev/null <` + bootNotePath("$t") + `; do i=$((i + 1)); [ $i -lt 480 ] || exit 0; sleep 0.25; done
printf '%s\n' "$a" | grep -qxE 'tc[A-Za-z0-9_-]{40,}' || exit 1
for i in 1 2 3 4 5; do sed "s/` + bootTopic + `/$t/g; s/` + bootListener + `/$a/g" <<'SORTIE' | bash && break; sleep 2; done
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
