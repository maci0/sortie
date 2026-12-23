package backend

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/textbound"
)

var grokEnvMarkCounter atomic.Uint64

// grokEnvMark returns a whitespace-only nonce line, new on every call, since
// Grok drops a write whose text matches an earlier version. It is a process
// counter plus random bytes: a wall-clock stamp repeats after a backward
// clock step or under a fixed simulator App.Now. The counter repeats across
// processes (each starts at 1), so the random half is read until full; on
// persistent rand failure the counter still guarantees in-process novelty.
func grokEnvMark() string {
	var b [8]byte
	for filled := 0; filled < len(b); {
		n, err := rand.Read(b[filled:])
		filled += n
		if err != nil {
			break
		}
	}
	return markLine(grokEnvMarkCounter.Add(1), b)
}

// markLine renders a counter and 8 random bytes as whitespace: a space per
// clear bit, a tab per set bit. Fields are fixed width (64+32+32 bits), so a
// field's leading zeros cannot shift bits into the next one: distinct inputs
// never render the same line, and Grok cannot drop the write as a repeat.
func markLine(n uint64, b [8]byte) string {
	var out [128]byte
	fields := [3]struct {
		v     uint64
		width int
	}{
		{n, 64},
		{uint64(binary.BigEndian.Uint32(b[:4])), 32},
		{uint64(binary.BigEndian.Uint32(b[4:])), 32},
	}
	i := 0
	for _, f := range fields {
		for bit := f.width - 1; bit >= 0; bit-- {
			if f.v>>uint(bit)&1 == 1 {
				out[i] = '\t'
			} else {
				out[i] = ' '
			}
			i++
		}
	}
	return string(out[:])
}

const (
	// Older versions wrote a boot terminal with this name for one launch. BootRendezvous adds a suffix
	// (bootTerminalName).
	bootTerminal = "sortie-tailcat"
	// legacyBootStart is their start command. They remove it, so BootRendezvous uses another.
	legacyBootStart = "true # sortie"
	bootStart       = "true # sortie boot"
	// A launch renews the date in its own terminal after bootRenew. Later launches remove terminals not
	// renewed for bootExpiry.
	bootRenew  = 30 * 24 * time.Hour
	bootExpiry = 90 * 24 * time.Hour
)

var bootTerminalPattern = regexp.MustCompile("^" + bootTerminal + "(-[0-9a-f]{8})?$")

// grokEnvLockTarget names the per-repo trust-lock target serializing a Grok
// personal environment read-modify-write across concurrent launches, in the
// cache dir beside the per-session agy log; the lock file (target plus .lock)
// is removed on release. The repo enters the name only as a hash, so no path
// component can be smuggled in.
func grokEnvLockTarget(repo string) (string, error) {
	d, err := sortieCacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(d, "sortie", "agy")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("grok env lock dir %s: %w", textbound.DisplayPath(dir), textbound.RedactFSErr(err))
	}
	sum := sha256.Sum256([]byte(repo))
	return filepath.Join(dir, "grok-env-"+hex.EncodeToString(sum[:8])), nil
}

// acquireGrokEnvLock serializes one repo's environment deploy/restore;
// the caller re-reads the environment inside it.
func acquireGrokEnvLock(ctx context.Context, repo string) (*trustLock, error) {
	target, err := grokEnvLockTarget(repo)
	if err != nil {
		return nil, err
	}
	return acquireTrustLock(ctx, target)
}

// Grok boots the last successful build, even after a newer environment reads back.
// Keep only reusable setup in snapshots. Session topics belong in the launch prompt.
//
// bootCommand, when set, builds the boot terminal's command from a seed and a date (BootRendezvous). Each key
// and script has its own terminal, so launches from several computers or beside each other share the
// environment. A terminal that fits is left alone, since each write costs a build. The returned seed is the
// one in this launch's terminal, also with an error if that terminal was already there. Terminals of other launches stay, bootCommand or not: they open SSH only
// when announced.
func prepareGrokEnv(ctx context.Context, repo string, install bool, now time.Time, bootCommand bootCommandFunc) (seed string, err error) {
	if !install {
		// Parallel replicas all come here, and rarely with anything to change. Queued on the lock, one slow
		// read each, the last would time out.
		rctx, cancel := context.WithTimeout(ctx, staleAfter/2) // as under the lock
		current, err := grokEnvJSON(rctx, repo)
		cancel()
		if err != nil {
			return "", err
		}
		if next, seed, _, err := planGrokEnv(current, install, now, bootCommand); err == nil && next == "" {
			return seed, nil
		}
	}
	lock, err := acquireGrokEnvLock(ctx, repo)
	if err != nil {
		return "", fmt.Errorf("lock the Grok environment of %s: %w", repo, err)
	}
	defer lock.release()
	ctx, cancel := lock.bound(ctx)
	defer cancel()
	current, err := grokEnvJSON(ctx, repo)
	if err != nil {
		return "", err
	}
	next, seed, found, err := planGrokEnv(current, install, now, bootCommand)
	if err == nil && next != "" { // "" if another launch wrote it first
		err = deployGrokEnvFrom(ctx, repo, next, current)
	}
	if err != nil {
		return found, err
	}
	return seed, nil
}

// planGrokEnv returns the environment prepareGrokEnv writes over current, or "" if current fits, and the
// seed of this launch's boot terminal in it. found is the seed if current already holds that terminal.
func planGrokEnv(current string, install bool, now time.Time, bootCommand bootCommandFunc) (next, seed, found string, err error) {
	expired := func(command string) bool {
		_, written, ok := parseBoot(command)
		return !ok || now.Sub(written) > bootExpiry
	}
	name, boot := "", ""
	if bootCommand != nil {
		if name, err = bootTerminalName(bootCommand); err != nil {
			return "", "", "", err
		}
		seed = newBootSeed()
		date := now
		command := bootTerminals(current)[name]
		if old, written, ok := parseBoot(command); ok {
			// The same seed keeps snapshots with the old date usable.
			if same, err := bootCommand(old, written); err == nil && same == command {
				seed, found = old, old
				if age := now.Sub(written); age > -24*time.Hour && age < bootRenew { // a fast clock wrote a later date
					date = written
				}
			}
		}
		if boot, err = bootCommand(seed, date); err != nil {
			return "", "", "", err
		}
	} else if _, legacy := bootTerminals(current)[bootTerminal]; !install && !legacy {
		return "", "", "", nil // expired terminals stay closed and can wait
	}
	next, err = launchEnvironment(current, install, name, boot, expired)
	if err == nil && sameJSON(current, next) {
		next = ""
	}
	return next, seed, found, err
}

// PruneBootTerminals returns the names of the boot terminals in repo's Grok environment ("OWNER/NAME") and,
// with apply, removes them.
func PruneBootTerminals(ctx context.Context, repo string, apply bool) ([]string, error) {
	repo = "github.com/" + repo
	lock, err := acquireGrokEnvLock(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("lock the Grok environment of %s: %w", repo, err)
	}
	defer lock.release()
	ctx, cancel := lock.bound(ctx)
	defer cancel()
	current, err := grokEnvJSON(ctx, repo)
	if err != nil {
		return nil, err
	}
	next, err := launchEnvironment(current, false, "", "", func(string) bool { return true })
	if err != nil {
		return nil, err
	}
	names := slices.Sorted(maps.Keys(bootTerminals(current)))
	if !apply || len(names) == 0 && !strings.Contains(current, `"`+bootStart+`"`) {
		return names, nil
	}
	if err := deployGrokEnvFrom(ctx, repo, next, current); err != nil {
		return nil, err
	}
	return names, nil
}

// toolchainsMark ends the install command sortie writes, so a later write replaces only its own.
const toolchainsMark = " # sortie toolchains"

// toolchainsInstall is the environment's install command: remote.Toolchains, inline as base64 so it
// needs no file in the repository.
func toolchainsInstall() string {
	return prefetchCmd() + "; echo " + base64.StdEncoding.EncodeToString(remote.Toolchains()) + " | base64 -d | bash" + toolchainsMark
}

// bootTerminals returns the commands of the boot terminals in envJSON by name.
func bootTerminals(envJSON string) map[string]string {
	var obj struct {
		Terminals []map[string]json.RawMessage `json:"terminals"`
	}
	if err := json.Unmarshal([]byte(envJSON), &obj); err != nil {
		return nil
	}
	found := map[string]string{}
	for _, term := range obj.Terminals {
		var name, command string
		if json.Unmarshal(term["name"], &name) == nil && bootTerminalPattern.MatchString(name) {
			_ = json.Unmarshal(term["command"], &command)
			found[name] = command
		}
	}
	return found
}

// launchEnvironment replaces sortie's own entries in envJSON. boot, when set, is the command of the boot
// terminal bootName. Of the other boot terminals it removes legacy ones and those whose command drop selects.
func launchEnvironment(envJSON string, installTools bool, bootName, boot string, drop func(command string) bool) (string, error) {
	var obj map[string]json.RawMessage
	if strings.TrimSpace(envJSON) != "" {
		if err := json.Unmarshal([]byte(envJSON), &obj); err != nil {
			return "", fmt.Errorf("environment.json is not a JSON object: %w", err)
		}
	}
	if obj == nil {
		obj = map[string]json.RawMessage{}
	}
	var terms []map[string]json.RawMessage
	if raw, ok := obj["terminals"]; ok {
		if err := json.Unmarshal(raw, &terms); err != nil {
			return "", fmt.Errorf("environment.json terminals is not a list of objects: %w", err)
		}
	}
	kept := make([]map[string]json.RawMessage, 0, len(terms)+1)
	present, boots := false, 0
	for _, t := range terms {
		var name, command string
		if json.Unmarshal(t["name"], &name) == nil && bootTerminalPattern.MatchString(name) {
			_ = json.Unmarshal(t["command"], &command)
			switch {
			case boot != "" && name == bootName:
				present = true
				t["command"], _ = json.Marshal(boot)
			case name == bootTerminal || drop(command):
				continue
			}
			boots++
		}
		kept = append(kept, t)
	}
	if boot != "" && !present {
		name, _ := json.Marshal(bootName)
		command, _ := json.Marshal(boot)
		kept = append(kept, map[string]json.RawMessage{"name": name, "command": command})
	}
	if installTools {
		var install string
		if raw, ok := obj["install"]; !ok || json.Unmarshal(raw, &install) == nil && strings.HasSuffix(install, toolchainsMark) {
			obj["install"], _ = json.Marshal(toolchainsInstall())
		}
	}
	var start string
	raw, hasStart := obj["start"]
	ours := json.Unmarshal(raw, &start) == nil && (start == bootStart || start == legacyBootStart)
	if boot != "" && (!hasStart || ours) { // terminals run only beside a start command
		obj["start"], _ = json.Marshal(bootStart)
	} else if boots == 0 && ours {
		delete(obj, "start")
	}
	// Always written, [] included: grok env deploy reports "saved" for {} yet leaves the old
	// environment in place.
	terminals, err := json.Marshal(kept)
	if err != nil {
		return "", err
	}
	obj["terminals"] = terminals
	out, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return "", err
	}
	return string(out) + "\n", nil
}

// grokEnvJSON returns the environment.json of the repo's personal Grok environment, "" when it has
// none.
func grokEnvJSON(ctx context.Context, repo string) (string, error) {
	var res struct {
		EnvironmentJSON string `json:"environmentJson"`
	}
	if err := rpc(ctx, "GetPersonalEnvironmentJson", map[string]string{"repoUrl": repo}, &res); err != nil {
		return "", fmt.Errorf("read the Grok environment of %s: %w", repo, err)
	}
	return res.EnvironmentJSON, nil
}

// deployOneGrokEnv is deployGrokEnvFrom's write+readback, split so the caller
// can skip it when the JSON value is unchanged (Grok drops such a write anyway).
func deployOneGrokEnv(ctx context.Context, repo, envJSON string) error {
	envJSON = strings.TrimRight(envJSON, "\n") + "\n" + grokEnvMark() + "\n"
	if err := rpc(ctx, "SetPersonalEnvironmentJson", map[string]string{"repoUrl": repo, "environmentJson": envJSON}, nil); err != nil {
		return fmt.Errorf("write the Grok environment of %s: %w", repo, err)
	}
	got, err := grokEnvJSON(ctx, repo)
	if err != nil {
		return err
	}
	// Compare JSON values, not text: the server may reformat its copy
	// (whitespace, key order, \uXXXX escapes for non-ASCII).
	if !sameJSON(got, envJSON) {
		return fmt.Errorf("the Grok environment of %s did not take the write", repo)
	}
	return nil
}

// deployGrokEnvFrom writes envJSON as repo's personal environment unless it equals current
// (read under the per-repo lock). Grok skips previously seen text, so deployOneGrokEnv adds a
// whitespace nonce (grokEnvMark) to every write.
func deployGrokEnvFrom(ctx context.Context, repo, envJSON, current string) error {
	if sameJSON(current, envJSON) || (strings.TrimSpace(current) == "" && strings.TrimSpace(envJSON) == "") {
		return nil
	}
	return deployOneGrokEnv(ctx, repo, envJSON)
}

// sameJSON reports whether a and b hold equal JSON values, whatever their formatting.
// Each side must be exactly one JSON document ("{} garbage" is not "{}"). Numbers compare
// via UseNumber in normalized decimal form (normalizeJSONNumber), cheap and exact even for
// a hostile document: float64 equates distinct integers past 2^53 (9007199254740993 ==
// 9007199254740992), skipping a changed environment's write, and big.Rat materializes
// 10^exp (1e10000000 != itself, after seconds of work).
func sameJSON(a, b string) bool {
	va, oka := decodeJSONValue(a)
	vb, okb := decodeJSONValue(b)
	return oka && okb && jsonValuesEqual(va, vb)
}

func decodeJSONValue(s string) (any, bool) {
	dec := json.NewDecoder(bytes.NewReader([]byte(s)))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, false
	}
	return v, true
}

func jsonValuesEqual(a, b any) bool {
	switch av := a.(type) {
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for k, x := range av {
			y, ok := bv[k]
			if !ok || !jsonValuesEqual(x, y) {
				return false
			}
		}
		return true
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !jsonValuesEqual(av[i], bv[i]) {
				return false
			}
		}
		return true
	case json.Number:
		bv, ok := b.(json.Number)
		if !ok {
			return false
		}
		ka, oka := normalizeJSONNumber(string(av))
		kb, okb := normalizeJSONNumber(string(bv))
		return oka && okb && ka == kb
	default:
		return a == b
	}
}

// downloadCache is where the Build keeps the tailcat and Tailscale tarballs. The bootstrap copies them
// from there and checks their SHA-256 again. A bad copy fails it without a new download, so prefetchCmd
// caches only a file that matches.
const downloadCache = `"$HOME/.cache/sortie"`

func tailcatURL() string {
	return "https://github.com/tailscale/tailcat/releases/download/v" + tailcatVersion + "/tailcat_" + tailcatVersion + "_linux_amd64.tar.gz"
}

func tailscaleURL() string {
	return "https://pkgs.tailscale.com/stable/tailscale_" + tailscaleVersion + "_amd64.tgz"
}

// fetchCmd copies the cached tarball for url to dst, else downloads it.
func fetchCmd(url, dst string) string {
	return `{ cp ` + downloadCache + `/` + path.Base(url) + ` ` + dst + ` 2>/dev/null || curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 30 --speed-limit 1024 --speed-time 60 -o ` + dst + ` ` + url + `; }`
}

// prefetchCmd fills downloadCache during a Build. A failure only costs the boot a download.
func prefetchCmd() string {
	dl := func(url, sum string) string {
		file := path.Base(url)
		return `curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 30 --speed-limit 1024 --speed-time 60 -o ` + file + `.part ` + url +
			` && echo "` + sum + `  ` + file + `.part" | sha256sum -c - && mv -f ` + file + `.part ` + file
	}
	return `( mkdir -p ` + downloadCache + ` && cd ` + downloadCache + ` && ` + dl(tailcatURL(), tailcatSHA256) + ` && ` + dl(tailscaleURL(), tailscaleSHA256) + ` ) || true`
}
