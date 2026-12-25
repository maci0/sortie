package vm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/maci0/sortie/internal/textbound"
)

const (
	// relaysFresh is the age up to which the list of tailcat relays is used without asking tailcat.dev, which
	// takes a second from afar. The relay of a machine can move before that, so a connection that fails
	// drops a list older than relaysOld, which is the limit of the tailcat library itself.
	relaysFresh = 24 * time.Hour
	relaysOld   = time.Hour
	maxRelays   = 1 << 20
)

// relayCache keeps that list in a file for the next command. It is a tailcat.DERPMapCache.
type relayCache struct {
	mu    sync.Mutex
	file  string // "" without one
	saved *savedRelays
}

type savedRelays struct {
	URL    string          `json:"url"`
	ETag   string          `json:"etag"`
	Stored time.Time       `json:"stored"`
	Relays json.RawMessage `json:"relays"`
}

var relays relayCache

// CacheRelays names the file that keeps the list of tailcat relays between commands.
func CacheRelays(file string) {
	relays.mu.Lock()
	defer relays.mu.Unlock()
	relays.file, relays.saved = file, nil
}

func (c *relayCache) load() *savedRelays {
	if c.saved == nil && c.file != "" {
		s := new(savedRelays)
		if b, err := textbound.ReadCappedFile(c.file, maxRelays); err == nil && json.Unmarshal(b, s) == nil {
			c.saved = s
		}
	}
	return c.saved
}

func (c *relayCache) Get(url string) (data []byte, etag string, storedAt time.Time, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.load()
	if s == nil || s.URL != url {
		return nil, "", time.Time{}, false
	}
	storedAt = s.Stored
	if age := time.Since(storedAt); age >= 0 && age < relaysFresh {
		storedAt = time.Now() // the library asks again after an hour
	} else if age < 0 {
		storedAt = time.Time{} // after a clock step
	}
	return s.Relays, s.ETag, storedAt, true
}

// Put replaces the list. A list that cannot be saved is fetched again by the next command.
func (c *relayCache) Put(url string, data []byte, etag string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.saved = &savedRelays{url, etag, time.Now(), data}
	return c.save()
}

func (c *relayCache) save() error {
	if c.file == "" {
		return nil
	}
	b, err := json.Marshal(c.saved)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.file), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(c.file), ".relays-*")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), c.file)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// failed makes the next connection ask for the list again if this one failed with an old one.
func (c *relayCache) failed() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.load(); s != nil && time.Since(s.Stored) > relaysOld {
		s.Stored = time.Time{} // the library uses it if asking fails
		_ = c.save()           // else the next command can fail the same way
	}
}
