package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Crafted session files must not reach shell/path/dial sinks: every field
// a later command acts on is validated on Load and on Save/SaveNew.
func TestLoadRejectsCraftedFields(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	cases := map[string]string{
		"0101-000000": `{"id":"0101-000000","backend":"ssh","transport":"ssh","addr":"-oProxyCommand=touch pwned","user":"-evil","agent":"a;b","branch":"-x","base":"zzz","repo":"../evil","dir":"relative/path","workdir":"relative/../evil"}`,
		"0102-000000": `{"id":"0102-000000","backend":"grok","transport":"tailcat","addr":"evil;rm"}`,
		"0103-000000": `{"id":"0103-000000","backend":"ssh","transport":"ssh","addr":"host:notaport"}`,
		"0104-000000": `{"id":"0104-000000","backend":"ssh","transport":"ssh","addr":"host:22","user":"-bad"}`,
		"0105-000000": `{"id":"0105-000000","backend":"ssh","branch":"-x"}`,
		"0106-000000": `{"id":"0106-000000","backend":"ssh","repo":"../evil"}`,
		"0107-000000": `{"id":"0107-000000","backend":"ssh","dir":"relative"}`,
		"0108-000000": `{"id":"0108-000000","backend":"ssh","workdir":"relative/../evil"}`,
		"0109-000000": `{"id":"0109-000000","backend":"ssh","base":"zzz"}`,
		"0110-000000": `{"id":"0110-000000","backend":"ssh","agent":"a;b"}`,
		"0111-000000": `{"id":"0111-000000","backend":"ssh","deploy_key_id":-1}`,
		"0112-000000": `{"id":"0112-000000","backend":"grok","topic":"evil/topic;rm"}`,
		"0113-000000": `{"id":"0113-000000","backend":"grok","topic":"sortie-XYZ"}`,
		// Right length and prefix, bad char at each end of the hex tail:
		// a ntfy.ValidTopic that only spot-checks the shape would route the
		// address wait at an attacker-chosen topic.
		"0116-000000": `{"id":"0116-000000","backend":"grok","topic":"sortie-;` + strings.Repeat("a", 31) + `"}`,
		"0117-000000": `{"id":"0117-000000","backend":"grok","topic":"sortie-` + strings.Repeat("a", 31) + `G"}`,
		"0118-000000": `{"id":"0118-000000","backend":"grok","topic":"sortie-` + strings.Repeat("A", 32) + `"}`,
		"0119-000000": `{"id":"0119-000000","backend":"grok","topic":"SORTIE-` + strings.Repeat("a", 32) + `"}`,
		"0120-000000": `{"id":"0120-000000","backend":"grok","topic":"sortie-` + strings.Repeat("a", 31) + `"}`,
		"0121-000000": `{"id":"0121-000000","backend":"grok","topic":"sortie-` + strings.Repeat("a", 33) + `"}`,
		"0122-000000": `{"id":"0122-000000","backend":"ssh","gauntlet_version":"` + strings.Repeat("v", 65) + `"}`,
		"0123-000000": `{"id":"0123-000000","backend":"ssh","sortie_version":"` + strings.Repeat("1", 65) + `"}`,
		"0114-000000": `{"id":"0114-000000","backend":"ssh","gauntlet_version":"v1.0.0\u001b[31m"}`,
		"0115-000000": `{"id":"0115-000000","backend":"ssh","sortie_version":"v1 0"}`,
		"0201-000000": `{"id":"0201-000000","backend":"ssh","name":"-x"}`,
		"0202-000000": `{"id":"0202-000000","backend":"grok","name":"bc-1"}`, // reads as a Grok agent ID
		"0203-000000": `{"id":"0203-000000","backend":"ssh","labels":["team=\u001b[31mx"]}`,
		"0204-000000": `{"id":"0204-000000","backend":"ssh","profile":"nope"}`,
		"0205-000000": `{"id":"0205-000000","backend":"ssh","profile":"custom","profile_name":"a b"}`,
		"0206-000000": `{"id":"0206-000000","backend":"ssh","profile":"bench","profile_name":"worker"}`,
		"0207-000000": `{"id":"0207-000000","backend":"ssh","profile":"bench","deploy_key_id":7}`,
		"0208-000000": `{"id":"0208-000000","backend":"ssh","profile":"bench","repo":"o/r","workdir":"~/.sortie/0208-000000/r"}`,
		"0209-000000": `{"id":"0209-000000","backend":"ssh","image":"--privileged"}`,
		"0210-000000": `{"id":"0210-000000","backend":"grok","rendezvous":"evil"}`,
		"0124-000000": `{"id":"0124-000000","backend":"grok","tmux_dir":"/tmp"}`,
		"0125-000000": `{"id":"0125-000000","backend":"agy","tmux_dir":"run/user/1000"}`,
		"0126-000000": `{"id":"0126-000000","backend":"agy","tmux_dir":"/tmp\u001b[31m"}`,
		"0127-000000": `{"id":"0127-000000","backend":"ssh","nomad_ip":"127.0.0.1"}`,
		"0128-000000": `{"id":"0128-000000","backend":"ssh","profile":"nomad","nomad_ip":"127.0.0.1\u001b[31m"}`,
		"0129-000000": `{"id":"0129-000000","backend":"ssh","profile":"nomad","nomad_ip":"not-an-ip"}`,
		"0130-000000": `{"id":"0130-000000","backend":"ssh","profile":"nomad","nomad_ip":"::1"}`,
		"0131-000000": `{"id":"0131-000000","backend":"ssh","cache_paths":[""]}`,
		"0211-000000": `{"id":"0211-000000","backend":"ssh","cache_paths":["~/ok\u001b[31m"]}`,
		"0212-000000": `{"id":"0212-000000","backend":"ssh","cache_paths":["~root/x"]}`,
		"0213-000000": `{"id":"0213-000000","backend":"ssh","cache_paths":["~/a/../b"]}`,
	}
	for id, body := range cases {
		if err := os.WriteFile(filepath.Join(st.Dir, id+".json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Load(id); err == nil || !strings.Contains(err.Error(), "corrupt") {
			t.Errorf("Load %s accepted crafted session, err = %v", id, err)
		}
	}
}

func TestSaveRejectsCraftedFields(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	bad := &Session{ID: NewID(time.Now()), Backend: "ssh", Repo: "../evil", Branch: "-x", Base: "zzz", Dir: "relative", Addr: "host:badport", Transport: "ssh", User: "-bad"}
	if err := st.Save(bad); err == nil {
		t.Errorf("Save accepted crafted %+v", bad)
	}
	if err := st.SaveNew(bad); err == nil {
		t.Errorf("SaveNew accepted crafted %+v", bad)
	}
	neg := &Session{ID: NewID(time.Now()), Backend: "ssh", DeployKeyID: -1}
	if err := st.Save(neg); err == nil {
		t.Errorf("Save accepted negative DeployKeyID %+v", neg)
	}
	if err := st.SaveNew(neg); err == nil {
		t.Errorf("SaveNew accepted negative DeployKeyID %+v", neg)
	}
}

// The acceptance side of the crafted-topic/version rows above: a topic in
// ntfy.NewTopicFrom's exact shape and a version at the 64-byte bound must
// round-trip, or a ntfy.ValidTopic/validVersion rejecting everything would
// pass the rejection tests while breaking every real cloud session's Load.
func TestValidTopicAndVersionRoundTrip(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	s := &Session{
		ID: NewID(time.Now()), Backend: "grok",
		Topic:           "sortie-" + strings.Repeat("a1", 16),
		GauntletVersion: strings.Repeat("v", 64),
		SortieVersion:   "v1.2.3",
		Transport:       TransportTailcat,
		Addr:            "tc12345678901234567890",
	}
	if err := st.Save(s); err != nil {
		t.Fatalf("Save valid topic/version: %v", err)
	}
	got, err := st.Load(s.ID)
	if err != nil {
		t.Fatalf("Load valid topic/version: %v", err)
	}
	if got.Topic != s.Topic || got.GauntletVersion != s.GauntletVersion {
		t.Errorf("round-trip topic/version = %q/%q, want %q/%q", got.Topic, got.GauntletVersion, s.Topic, s.GauntletVersion)
	}
	for _, bad := range []*Session{
		{ID: NewID(time.Now()), Backend: "grok", Topic: "sortie-" + strings.Repeat("a", 33)},
		{ID: NewID(time.Now()), Backend: "ssh", GauntletVersion: strings.Repeat("v", 65)},
		{ID: NewID(time.Now()), Backend: "ssh", SortieVersion: strings.Repeat("1", 65)},
	} {
		if err := st.Save(bad); err == nil {
			t.Errorf("Save accepted out-of-bound %+v", bad)
		}
	}
}

func TestTmuxDirRoundTrip(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	s := &Session{ID: NewID(time.Now()), Backend: "agy", TmuxDir: "/tmp"}
	if err := st.Save(s); err != nil {
		t.Fatal(err)
	}
	if got, err := st.Load(s.ID); err != nil || got.TmuxDir != s.TmuxDir {
		t.Errorf("loaded %+v, %v; want tmux_dir %q", got, err, s.TmuxDir)
	}
	s.TmuxDir = "/tmp/\xff" // JSON would store another directory
	if err := st.Save(s); err == nil {
		t.Error("Save accepted a tmux_dir that is not UTF-8")
	}
}

func TestNomadIPAndCachePathsRoundTrip(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	s := &Session{
		ID:         NewID(time.Now()),
		Backend:    "ssh",
		Profile:    "nomad",
		NomadIP:    "127.0.0.1",
		CachePaths: []string{"build cache", "~/missing"},
	}
	if err := st.Save(s); err != nil {
		t.Fatalf("Save valid nomad_ip/cache_paths: %v", err)
	}
	got, err := st.Load(s.ID)
	if err != nil || got.NomadIP != "127.0.0.1" || len(got.CachePaths) != 2 {
		t.Fatalf("Load = %+v, %v", got, err)
	}
	for _, bad := range []*Session{
		{ID: NewID(time.Now()), Backend: "ssh", NomadIP: "127.0.0.1"},
		{ID: NewID(time.Now()), Backend: "ssh", Profile: "nomad", NomadIP: "127.0.0.\xff"},
		{ID: NewID(time.Now()), Backend: "ssh", CachePaths: []string{"../escape"}},
	} {
		if err := st.Save(bad); err == nil {
			t.Errorf("Save accepted invalid %+v", bad)
		}
	}
}
