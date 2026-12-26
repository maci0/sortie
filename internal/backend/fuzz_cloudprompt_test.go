package backend

import (
	"encoding/base64"
	neturl "net/url"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/maci0/sortie/internal/ntfy"
)

// FuzzCloudPrompt fuzzes the ntfy base URL and topic, spliced unquoted
// into the shell block a cloud agent runs as written (curl ...
// <base><topic>): a shell metacharacter, whitespace, userinfo/query/
// fragment, or path reshaping in an accepted value is command injection on
// the VM or a redirected address post. The pubkey is a fixed valid line
// (gated by FuzzValidPubKey), so acceptance must equal base gate AND topic
// gate, and every accepted splice must re-parse as the same https (or
// loopback-http) URL with the topic as final path segment and no
// shell-breaking character in the spliced word.
func FuzzCloudPrompt(f *testing.F) {
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA= me"
	bases := []string{
		"https://ntfy.sh/",
		"https://ntfy.sh",
		"https://ntfy.sh/prefix/",
		"https://ntfy.sh/prefix",
		"http://127.0.0.1:1234/",
		"http://localhost:8080/",
		"http://[::1]:9000/",
		"https://NTFY.SH/",
		"https://ntfy.sh:443/",
		"https://ntfy.sh/; rm -rf ~ #",
		"https://ntfy.sh/$(touch pwned)/",
		"https://ntfy.sh/`touch pwned`/",
		"https://ntfy.sh/ x",
		"https://ntfy.sh/\t",
		"http://ntfy.sh/",
		"http://127.0.0.1@evil.example/",
		"https://ntfy.sh%09@evil.example/",
		"https://user@ntfy.sh/",
		"https://user:pass@ntfy.sh/",
		"https://ntfy.sh/?x=1",
		"https://ntfy.sh/?",
		"https://ntfy.sh/#frag",
		"https://ntfy.sh/../etc",
		"https://ntfy.sh/%2e%2e/",
		"https://ntfy.sh\\@evil.example/",
		"//ntfy.sh/",
		"https:ntfy.sh/",
		"ftp://ntfy.sh/",
		"https://",
		"https://:443/",
		"",
		"https://ntfy.sh/a|b",
		"https://ntfy.sh/a&b",
		"https://ntfy.sh/a'b",
		`https://ntfy.sh/a"b`,
		"https://ntfy.sh/%zz/",
	}
	topics := []string{
		"sortie-abc",
		"sortie-0123456789abcdef0123456789abcdef",
		"sortie-ABC-123",
		"sortie-a",
		"sortie-" + strings.Repeat("a", 60),
		"sortie-" + strings.Repeat("a", 61),
		"sortie-",
		"sortie-a/b",
		"sortie-a?x=1",
		"sortie-a#x",
		"sortie-a b",
		"sortie-a$(touch pwned)",
		"sortie-a`id`",
		"sortie-a;b",
		"sortie-a_b",
		"sortie-a.b",
		"sortie-café",
		"SORTIE-abc",
		"evil",
		"",
	}
	for _, b := range bases {
		for _, tp := range topics[:4] {
			f.Add(b, tp)
		}
	}
	for _, tp := range topics {
		f.Add("https://ntfy.sh/", tp)
	}
	f.Fuzz(func(t *testing.T, base, topic string) {
		if len(base) > 512 || len(topic) > 512 {
			return
		}
		prompt, err := cloudPrompt(NtfyRendezvous{&ntfy.Client{Base: base}}, topic, key, 540, "", false)
		baseOK := validPromptBase(base) == nil
		topicOK := validPromptTopic(topic)
		if (err == nil) != (baseOK && topicOK) {
			t.Fatalf("cloudPrompt(base %q, topic %q) err=%v; gates baseOK=%v topicOK=%v", base, topic, err, baseOK, topicOK)
		}
		if err != nil {
			if prompt != "" {
				t.Fatalf("cloudPrompt(%q, %q) refused but returned prompt %q", base, topic, prompt)
			}
			return
		}
		// The word the agent's shell runs: base with a trailing slash, then
		// the topic as one path segment.
		spliced := strings.TrimSuffix(base, "/") + "/" + topic
		if !strings.Contains(prompt, spliced) {
			t.Fatalf("cloudPrompt(%q, %q) prompt lacks spliced URL %q", base, topic, spliced)
		}
		for _, r := range spliced {
			if r < 0x20 || r == 0x7f || strings.ContainsRune(" \t\r\n\"'`$\\;|&<>(){}[]!#*?~^", r) {
				t.Fatalf("cloudPrompt(%q, %q) accepted shell-breaking %q in spliced URL %q", base, topic, r, spliced)
			}
		}
		u, perr := neturl.Parse(spliced)
		if perr != nil {
			t.Fatalf("cloudPrompt(%q, %q) spliced URL %q does not re-parse: %v", base, topic, spliced, perr)
		}
		bu, berr := neturl.Parse(base)
		if berr != nil {
			t.Fatalf("accepted base %q does not re-parse: %v", base, berr)
		}
		if u.Scheme != bu.Scheme || u.Hostname() != bu.Hostname() || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			t.Fatalf("cloudPrompt(%q, %q) spliced %q reshaped the base URL (scheme/host/user/query/fragment)", base, topic, spliced)
		}
		switch u.Scheme {
		case "https":
		case "http":
			h := u.Hostname()
			if h != "127.0.0.1" && h != "::1" && h != "localhost" {
				t.Fatalf("cloudPrompt(%q, %q) accepted non-loopback http base %q", base, topic, spliced)
			}
		default:
			t.Fatalf("cloudPrompt(%q, %q) accepted scheme %q", base, topic, u.Scheme)
		}
		if !strings.HasSuffix(u.Path, "/"+topic) {
			t.Fatalf("cloudPrompt(%q, %q) spliced path %q does not end in topic segment", base, topic, u.Path)
		}
		// The key line rides verbatim (comment stripped) in double quotes;
		// nothing accepted may terminate that quoting.
		wantKey := `"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="`
		if !strings.Contains(prompt, "--ssh-authorized-keys="+wantKey) {
			t.Fatalf("cloudPrompt(%q, %q) prompt lacks intact quoted key %s", base, topic, wantKey)
		}
		if strings.Contains(prompt, " me\"") || strings.Contains(prompt, "\n"+base+"\n") {
			t.Fatalf("cloudPrompt(%q, %q) leaked pubkey comment or bare base line", base, topic)
		}
	})
}

// FuzzCloudPromptBaseTopic fuzzes validPromptBase/validPromptTopic through
// cloudPrompt (FuzzValidPubKey covers the key half of the splice gate).
// Both are spliced unquoted into the agent's shell block (curl ...
// %[4]s%[5]s), so an accepted value must carry no shell metacharacter,
// whitespace or newline, and re-parse as an absolute https (loopback http)
// URL with no userinfo, query, fragment or ".." segment; a miss is command
// injection on the VM. The key is a fixed valid blob.
func FuzzCloudPromptBaseTopic(f *testing.F) {
	blob := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef-structurally-valid-blob"))
	key := "ssh-ed25519 " + blob
	for _, tc := range [][2]string{
		{"https://ntfy.sh/", "sortie-abc"},
		{"https://ntfy.sh", "sortie-" + strings.Repeat("a", 32)},
		{"http://127.0.0.1:1234/", "sortie-abc"},
		{"http://localhost:9999/x/", "sortie-A0-9z"},
		{"https://ntfy.sh/sub/path/", "sortie-abc"},
		{"https://ntfy.sh/; rm -rf ~ #", "sortie-abc"},
		{"https://ntfy.sh/$(touch pwned)/", "sortie-abc"},
		{"https://user@ntfy.sh/", "sortie-abc"},
		{"https://ntfy.sh/?x=1", "sortie-abc"},
		{"https://ntfy.sh/#frag", "sortie-abc"},
		{"https://ntfy.sh/../etc", "sortie-abc"},
		{"http://ntfy.sh/", "sortie-abc"},
		{"", "sortie-abc"},
		{"https://ntfy.sh/", "sortie-abc; rm -rf ~"},
		{"https://ntfy.sh/", "sortie-a/b"},
		{"https://ntfy.sh/", "sortie-a?x=1"},
		{"https://ntfy.sh/", "evil"},
		{"https://ntfy.sh/", ""},
		{"https://ntfy.sh/", "sortie-a b"},
		{"https://ntfy.sh/", "sortie-"},
		{"https://\xc6", "sortie-0"},
		{"https://ntfy.sh/\x01", "sortie-abc"},
		{"https://ntfy.sh/\x7f", "sortie-abc"},
	} {
		f.Add(tc[0], tc[1])
	}
	f.Fuzz(func(t *testing.T, base, topic string) {
		if len(base) > 512 || len(topic) > 256 {
			return
		}
		prompt, err := cloudPrompt(NtfyRendezvous{&ntfy.Client{Base: base}}, topic, key, 1, "", false)
		if err != nil {
			return
		}
		// Accepted base: cloudPrompt adds a missing trailing slash before
		// splicing, so splice checks use that form.
		splicedBase := strings.TrimSuffix(base, "/") + "/"
		if !strings.Contains(prompt, splicedBase+topic) {
			t.Fatalf("cloudPrompt(%q,%q) accepted but prompt lacks spliced %q%q", base, topic, splicedBase, topic)
		}
		u, perr := neturl.Parse(base)
		if perr != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			t.Fatalf("cloudPrompt accepted base %q that does not re-parse clean: %v", base, perr)
		}
		switch u.Scheme {
		case "https":
		case "http":
			h := u.Hostname()
			if h != "127.0.0.1" && h != "::1" && h != "localhost" {
				t.Fatalf("cloudPrompt accepted http base %q to non-loopback host %q", base, h)
			}
		default:
			t.Fatalf("cloudPrompt accepted base %q with scheme %q", base, u.Scheme)
		}
		if u.Path != "" && u.Path != "/" && strings.Contains(u.Path, "..") {
			t.Fatalf("cloudPrompt accepted base %q with .. in path %q", base, u.Path)
		}
		for _, r := range base {
			if r < 0x20 || r == 0x7f || strings.ContainsRune(" \t\r\n\"'`$\\;|&<>(){}[]!#*?~^", r) {
				t.Fatalf("cloudPrompt accepted base %q containing shell-breaking %q", base, r)
			}
		}
		if !utf8.ValidString(base) {
			t.Fatalf("cloudPrompt accepted invalid-UTF-8 base %q", base)
		}
		// Accepted topic: one sortie- shaped path segment, spliced right
		// after the base in the curl argument.
		if !strings.HasPrefix(topic, ntfy.TopicPrefix) || len(topic) <= len(ntfy.TopicPrefix) || len(topic) > 64 {
			t.Fatalf("cloudPrompt accepted topic %q outside sortie- shape", topic)
		}
		for _, r := range topic[len(ntfy.TopicPrefix):] {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				t.Fatalf("cloudPrompt accepted topic %q containing %q", topic, r)
			}
		}
		if !strings.Contains(prompt, splicedBase+topic) {
			t.Fatalf("cloudPrompt(%q,%q) accepted but prompt lacks spliced %q%q", base, topic, splicedBase, topic)
		}
		// The topic also names the VM's stale-dir link
		// (/tmp/sortie-tailcat-<topic>.current); a "/" would reshape it.
		if strings.ContainsAny(topic, "/\\") {
			t.Fatalf("cloudPrompt accepted topic %q with path separator", topic)
		}
	})
}

func TestValidPromptBaseRejectsHostlessPort(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"https://:443/", "https://:443", "http://:8080/"} {
		if err := validPromptBase(bad); err == nil {
			t.Errorf("validPromptBase(%q) = nil, want error", bad)
		}
	}
}
