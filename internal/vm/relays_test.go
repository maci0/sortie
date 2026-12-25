package vm

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
)

var _ tailcat.DERPMapCache = &relayCache{}

func TestRelayCache(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sortie", "relays.json")
	next := func() *relayCache { return &relayCache{file: file} } // as in another command
	if _, _, _, ok := next().Get("u"); ok {
		t.Fatal("a list without a file")
	}
	if err := next().Put("u", []byte(`{"a":1}`), "tag"); err != nil {
		t.Fatal(err)
	}
	if ents, err := os.ReadDir(filepath.Dir(file)); err != nil || len(ents) != 1 {
		t.Errorf("%v, %v", ents, err)
	}
	const fresh, stale = true, false
	for _, c := range []struct {
		age   time.Duration
		fails bool
		want  bool
	}{
		{0, false, fresh}, {0, true, fresh}, {2 * relaysOld, false, fresh}, {2 * relaysOld, true, stale},
		{2 * relaysFresh, false, stale}, {-time.Hour, false, stale},
	} {
		cache := next()
		cache.load().Stored = time.Now().Add(-c.age)
		if err := cache.save(); err != nil {
			t.Fatal(err)
		}
		if c.fails {
			cache.failed()
			cache = next()
		}
		data, etag, stored, ok := cache.Get("u")
		if !ok || string(data) != `{"a":1}` || etag != "tag" || (time.Since(stored) < relaysOld) != c.want {
			t.Errorf("age %v, failed %t: %q %q %v %t", c.age, c.fails, data, etag, stored, ok)
		}
	}
	if _, _, _, ok := next().Get("other"); ok {
		t.Error("the list of another address")
	}
	if err := os.WriteFile(file, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, ok := next().Get("u"); ok {
		t.Error("a list from a broken file")
	}
	var memory relayCache
	if err := memory.Put("u", []byte("{}"), ""); err != nil {
		t.Fatal(err)
	}
	if _, _, _, ok := memory.Get("u"); !ok {
		t.Error("no list without a file")
	}
}
