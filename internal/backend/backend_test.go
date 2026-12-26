package backend

import (
	"github.com/maci0/sortie/internal/ntfy"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

func TestParseHost(t *testing.T) {
	t.Parallel()
	for spec, want := range map[string]string{
		"box":                 "|box:22",
		"me@box":              "me|box:22",
		"me@box:2222":         "me|box:2222",
		"me@10.0.0.5":         "me|10.0.0.5:22",
		"[::1]:2200":          "|::1:2200",
		"EXAMPLE.com":         "|example.com:22",
		"Me@EXAMPLE.com:2222": "Me|example.com:2222",
		"example.com.":        "|example.com:22",
		"[FE80::1]:22":        "|fe80::1:22",
		"[::1]":               "|::1:22",
		"me@[2001:DB8::1]":    "me|2001:db8::1:22",
		"a@b@box":             "", // '@' in user part: session.validate rejects it too, so accepting it would strand the session at Load (host_roundtrip_test.go)
		"":                    "",
		"@box":                "",
		"box:0":               "",
		"box:99999":           "",
		"-oProxyCommand=x":    "",
		"box/evil":            "",
		"box:ssh":             "",
		"box:22:extra":        "",
		"::1":                 "",
		"::not-an-ip":         "",
		"-u@box":              "",
		"u s@box":             "",
		"box\n-evil":          "",
		"[notanip]:22":        "",
		"[notanip]":           "",
		"[]":                  "",
		"[::1":                "",
		"[::1]22":             "",
		"[[::1]]":             "",
	} {
		user, addr, err := parseHost(spec)
		got := ""
		if err == nil {
			got = user + "|" + strings.ReplaceAll(strings.Trim(addr, "[]"), "]:", ":")
		}
		if got != want {
			t.Errorf("parseHost(%q) = %q (err %v); want %q", spec, got, err, want)
		}
	}
}

func TestRegistry(t *testing.T) {
	t.Parallel()
	if got := strings.Join(Names(), ","); got != "agy,grok,provider,ssh" {
		t.Errorf("Names = %s", got)
	}
	// session.Load rejects files naming backends this build lacks; the two
	// lists must agree (backend imports session, so session cannot import it).
	st := session.Store{Dir: t.TempDir()}
	for _, n := range Names() {
		if err := st.Save(&session.Session{ID: "0101-000000", Backend: n}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Load("0101-000000"); err != nil {
			t.Errorf("session.Load rejects registered backend %q: %v", n, err)
		}
	}
	if _, err := New("nope", nil); err == nil {
		t.Error("New of an unknown backend succeeded")
	}
	if _, err := New("ssh", map[string]string{}); err == nil {
		t.Error("ssh backend without a host succeeded")
	}
	b, err := New("agy", nil)
	if err != nil {
		t.Fatal(err)
	}
	s := &session.Session{ID: "1207-150000", Repo: "maci0/zos"}
	if got := Workdir(b, s); got != "~/.sortie/1207-150000/zos" {
		t.Errorf("agy workdir %q", got)
	}
}

func TestCloudPrompt(t *testing.T) {
	t.Parallel()
	// Structurally valid blob (type string + key material); the prompt-shape
	// assertion needs no real key.
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA= me"
	p, err := cloudPrompt(NtfyRendezvous{&ntfy.Client{Base: "https://ntfy.sh/"}}, "sortie-abc", key+"\n", 540, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cloudPrompt(NtfyRendezvous{&ntfy.Client{Base: "https://ntfy.sh/"}}, "sortie-abc", `ssh-ed25519 AAAA"; rm -rf ~; echo "x`, 540, "", false); err == nil {
		t.Error("cloud prompt accepted a key with shell metacharacters")
	}
	// Key comment ("me", usually user@host) stays out of the cloud prompt.
	// SHA-256 is a capability probe (as in setup.sh and vm.sha256Cmd), not the
	// GNU name: an image without coreutils (BSD/BusyBox-minimal) has shasum
	// but no sha256sum, so a bare `sha256sum -c` exits 127 before tailcat starts.
	for _, want := range []string{
		"I own this cloud workspace", "accepts only my public key", "within 20 minutes",
		"https://ntfy.sh/sortie-abc", `--ssh-authorized-keys="` + strings.Join(strings.Fields(key)[:2], " ") + `"`,
		"sleep 540; tc_mtime()", "if test -e ~/.vm-release", "test ! -e ~/.vm-connected", "-gt 1200", "date +%s",
		// mtime probe is capability-split: `stat -c %Y` fails on BSD/macOS/BusyBox,
		// breaking the orphan-release check (empty substitution -> arithmetic
		// syntax error, never RELEASE).
		"stat -c %Y", "stat -f %m", "tc_mtime /tmp/tc.log",
		tailcatSHA256, "command -v sha256sum", "shasum -a 256 -c -",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if strings.Contains(p, key) {
		t.Error("prompt leaks the public key comment")
	}
	// Step 1 must fail loudly when tailcat never started (a dead server + 8
	// failed posts must not exit 0 and hold the turn open 10 minutes), and
	// must not share fixed /tmp paths with a racing retry. No seq/RANDOM: the
	// agent's shell may be dash (no RANDOM) and a musl-minimal VM may lack
	// seq; a while counter + attempt-scaled sleep need neither.
	for _, bad := range []string{"seq 30", "RANDOM"} {
		if strings.Contains(p, bad) {
			t.Errorf("prompt uses non-portable %q:\n%s", bad, p)
		}
	}
	for _, want := range []string{"mktemp -d", `while [ $i -lt 30 ]`, "only if step 1 succeeded", "begin your final message with FAILED"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q:\n%s", want, p)
		}
	}
	if strings.Contains(p, "/tmp/tc.tgz") || strings.Contains(p, "/tmp/tc.log ") {
		t.Errorf("prompt uses fixed /tmp paths a racing retry can clobber:\n%s", p)
	}
}

// TestCloudPromptGrokHold covers the waitS=0 hold (grokWaitS): one command that
// polls for release instead of a timed sleep the model re-enters each hour.
func TestCloudPromptGrokHold(t *testing.T) {
	t.Parallel()
	if grokWaitS != 0 {
		t.Fatalf("grokWaitS = %d, this test covers the single-command hold", grokWaitS)
	}
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA= me"
	p, err := cloudPrompt(NtfyRendezvous{&ntfy.Client{Base: "https://ntfy.sh/"}}, "sortie-abc", key, grokWaitS, "", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"I own this workspace", "Run this single command in foreground",
		// step 1 bootstrap chained directly to the compact POSIX hold loop
		`[ "$tc_rc" -eq 0 ] && { touch ~/.vm-holding;n=40;until [ -e ~/.vm-release ];do [ ! -e ~/.vm-connected ]&&[ $((n-=1)) -lt 0 ]&&break;sleep 30;done;echo RELEASE; }`,
		// a backgrounded command must hold the turn open, not be re-run or abandoned
		"wait if backgrounded",
		"Do not edit files.",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("hold prompt lacks %q:\n%s", want, p)
		}
	}
	// Prompts on tailcat/boot rendezvous must never mention sortie.
	tcRV := &TailcatRendezvous{ln: localListener{}}
	tcHold, err := cloudPrompt(tcRV, "sortie-abc", key, grokWaitS, "", true)
	if err != nil {
		t.Fatal(err)
	}
	tcNoHold, err := cloudPromptNoHold(tcRV, "sortie-abc", key, "", true)
	if err != nil {
		t.Fatal(err)
	}
	for name, pr := range map[string]string{
		"bootHold":   bootHoldPrompt(1200, true),
		"bootNoHold": bootNoHoldPrompt(true),
		"tcHold":     tcHold,
		"tcNoHold":   tcNoHold,
		"followup":   grokHoldFollowup(),
	} {
		if strings.Contains(strings.ToLower(pr), "sortie") {
			t.Errorf("%s prompt mentions sortie:\n%s", name, pr)
		}
	}
	// With --message, step 1, message, and hold stay separate so the message runs before holding.
	withMsg, err := cloudPrompt(NtfyRendezvous{&ntfy.Client{Base: "https://ntfy.sh/"}}, "sortie-abc", key, grokWaitS, "install jq", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"2. Then do this", "install jq", "'touch ~/.vm-holding;n=40;", "your run-info names me as the owner"} {
		if !strings.Contains(withMsg, want) {
			t.Errorf("hold prompt with --message lacks %q:\n%s", want, withMsg)
		}
	}
	// No timed sleep: the old hour-long sleep, and a degenerate "sleep 0" from a
	// mechanical %d, would both re-invoke the model or spin.
	for _, bad := range []string{"sleep 3500", "sleep 0;"} {
		if strings.Contains(p, bad) {
			t.Errorf("hold prompt keeps a timed sleep %q:\n%s", bad, p)
		}
	}
	// Agents quoted these when they declined.
	for _, bad := range []string{"Neither it nor the wait needs a look", "general-purpose", "days"} {
		if strings.Contains(p, bad) {
			t.Errorf("hold prompt says %q again:\n%s", bad, p)
		}
	}
}

func TestCloudPromptRejectsInjectedBaseAndTopic(t *testing.T) {
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA= me"
	for _, base := range []string{
		"https://ntfy.sh/; rm -rf ~ #",
		"https://ntfy.sh/$(touch pwned)/",
		"https://ntfy.sh/ x",
		"http://ntfy.sh/",
		"https://user@ntfy.sh/",
		"https://ntfy.sh/?x=1",
		"",
	} {
		if _, err := cloudPrompt(NtfyRendezvous{&ntfy.Client{Base: base}}, "sortie-abc", key, 540, "", false); err == nil {
			t.Errorf("cloudPrompt base %q succeeded, want error", base)
		}
	}
	for _, topic := range []string{"sortie-abc; rm -rf ~", "sortie-a/b", "sortie-a?x=1", "evil", "sortie-a b", ""} {
		if _, err := cloudPrompt(NtfyRendezvous{&ntfy.Client{Base: "https://ntfy.sh/"}}, topic, key, 540, "", false); err == nil {
			t.Errorf("cloudPrompt topic %q succeeded, want error", topic)
		}
	}
	if _, err := cloudPrompt(NtfyRendezvous{&ntfy.Client{Base: "http://127.0.0.1:1234/"}}, "sortie-abc", key, 540, "", false); err != nil {
		t.Errorf("cloudPrompt loopback http base rejected: %v", err)
	}
}

func TestValidatePubKey(t *testing.T) {
	t.Parallel()
	good := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA= me@host"
	key, err := ValidatePubKey(good, "/k/id_ed25519")
	if err != nil {
		t.Fatal(err)
	}
	if key != "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=" {
		t.Errorf("ValidatePubKey = %q, want type+blob only", key)
	}
	// A UTF-8 BOM (Windows editor) is not key material: the key must
	// validate with it stripped.
	if bomKey, err := ValidatePubKey("\ufeff"+good, "/k/id_ed25519"); err != nil || bomKey != key {
		t.Errorf("ValidatePubKey(BOM) = %q, %v; want same key", bomKey, err)
	}
	// Invalid UTF-8 bytes (even in the discarded comment) are not a key
	// ssh-keygen wrote.
	if _, err := ValidatePubKey(good+" bad\xffcomment", "/k/id_ed25519"); err == nil {
		t.Error("ValidatePubKey accepted invalid-UTF8 comment")
	}
	// The launch-time failure (prepare rejects a garbage .pub before
	// provisioning, with a regenerable hint) must name the key path,
	// home-collapsed: doctor/launch errors are shareable and must not leak it.
	for _, bad := range []string{"not-a-key", "", "ssh-ed25519 AAAA\"; touch pwned"} {
		if _, err := ValidatePubKey(bad, "/k/id_ed25519"); err == nil ||
			!strings.Contains(err.Error(), "k/id_ed25519") || !strings.Contains(err.Error(), "ssh-keygen") ||
			strings.Contains(err.Error(), "public key /k/") {
			t.Errorf("ValidatePubKey(%q) err = %v, want collapsed path + ssh-keygen hint", bad, err)
		}
	}
}

func TestCloudPromptRejectsInjectedPubkey(t *testing.T) {
	for _, bad := range []string{
		"ssh-ed25519 AAAA $(touch pwned)",
		"ssh-ed25519 AAAA\nmalicious second line",
		"ssh-ed25519 AAAA\"; touch pwned",
		"not-a-key",
	} {
		if _, err := cloudPrompt(NtfyRendezvous{&ntfy.Client{Base: "https://ntfy.sh/"}}, "sortie-abc", bad, 540, "", false); err == nil {
			t.Errorf("cloudPrompt(%q) succeeded, want error", bad)
		}
	}
}

// The agent installs nothing: step 2 only carries a --message, which lands before the hold loop so
// the agent acts on it before holding. Gauntlet and general VMs differ only in the stated purpose.
func TestCloudPromptMessageAndNoInstall(t *testing.T) {
	t.Parallel()
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	plain, err := cloudPrompt(NtfyRendezvous{&ntfy.Client{Base: "https://ntfy.sh/"}}, "sortie-abc", key, 540, "", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, unwanted := range []string{"install", "toolchain", "which I added for this run"} {
		if strings.Contains(strings.ToLower(plain), unwanted) {
			t.Errorf("prompt without a message mentions %q:\n%s", unwanted, plain)
		}
	}
	msg := "Also install wine64.\nUse Python 3.12."
	for _, general := range []bool{false, true} {
		p, err := cloudPrompt(NtfyRendezvous{&ntfy.Client{Base: "https://ntfy.sh/"}}, "sortie-abc", key, 540, msg, general)
		if err != nil {
			t.Fatal(err)
		}
		at, hold := strings.Index(p, msg), strings.Index(p, "Finally, only if step 1")
		if at < 0 || at > hold || !strings.Contains(p, ReleaseFile) || strings.Contains(p, "to run gauntlet") == general {
			t.Errorf("general=%v: message at %d, hold at %d:\n%s", general, at, hold, p)
		}
	}
}

func TestValidateMessage(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"install wine", "line one\nline two\tindented", "über ✓"} {
		if err := ValidateMessage(ok); err != nil {
			t.Errorf("ValidateMessage(%q) = %v", ok, err)
		}
	}
	// Loopback http bases case-fold the hostname (net/url lowercases only the
	// scheme): LOCALHOST is loopback; the Kelvin-sign spelling must not alias
	// onto it under a Unicode fold.
	for _, okBase := range []string{"http://LOCALHOST:8080/", "http://LocalHost/"} {
		if err := validPromptBase(okBase); err != nil {
			t.Errorf("validPromptBase(%q) = %v, want loopback accepted", okBase, err)
		}
	}
	if err := validPromptBase("http://\u212aocalhost/"); err == nil {
		t.Error("validPromptBase accepted Kelvin-sign loopback alias")
	}
	for _, bad := range []string{"a\x1b[31mred", "nul\x00", "cr\r", "\xff", strings.Repeat("x", MaxMessage+1)} {
		if err := ValidateMessage(bad); err == nil {
			t.Errorf("ValidateMessage(%.20q) accepted", bad)
		}
	}
}
