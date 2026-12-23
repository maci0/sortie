package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidateRejectsInvisibleAndC1(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	bad := map[string]string{
		"branch-bidi":  "{\"id\":\"0101-000000\",\"backend\":\"ssh\",\"branch\":\"main\\u202eevil\"}",
		"branch-zwsp":  "{\"id\":\"0102-000000\",\"backend\":\"ssh\",\"branch\":\"main\\u200bevil\"}",
		"dir-nel":      "{\"id\":\"0103-000000\",\"backend\":\"ssh\",\"dir\":\"/r/x\\u0085evil\"}",
		"workdir-bidi": "{\"id\":\"0104-000000\",\"backend\":\"ssh\",\"workdir\":\"/r/\\u202eevil\"}",
		"args-c1":      "{\"id\":\"0105-000000\",\"backend\":\"ssh\",\"args\":[\"ok\\u0085bad\"]}",
		"user-zwj":     "{\"id\":\"0106-000000\",\"backend\":\"ssh\",\"user\":\"a\\u200db\"}",
		"branch-bom":   "{\"id\":\"0107-000000\",\"backend\":\"ssh\",\"branch\":\"main\\ufeffevil\"}",
		"repo-zwsp":    "{\"id\":\"0108-000000\",\"backend\":\"ssh\",\"repo\":\"o/r\\u200bx\"}",
		"addr-nel":     "{\"id\":\"0109-000000\",\"backend\":\"ssh\",\"transport\":\"ssh\",\"addr\":\"host\\u0085:22\"}",
	}
	for name, body := range bad {
		id := strings.Split(body, "\"")[3]
		if err := os.WriteFile(filepath.Join(st.Dir, id+".json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Load(id); err == nil {
			t.Errorf("%s: Load accepted invisible/C1 character", name)
		}
	}
	ok := &Session{ID: NewID(time.Now()), Backend: "ssh", Dir: "/r/caf\u00e9", Branch: "caf\u00e9-\u65e5\u672c"}
	if err := st.Save(ok); err != nil {
		t.Fatalf("Save legitimate Unicode: %v", err)
	}
	if _, err := st.Load(ok.ID); err != nil {
		t.Errorf("Load legitimate Unicode: %v", err)
	}
}

func TestLoadRejectsInvalidUTF8File(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	body := append([]byte("{\"id\":\"0101-000000\",\"backend\":\"ssh\",\"dir\":\"/r/"), 0xff)
	body = append(body, []byte("\"}")...)
	if err := os.WriteFile(filepath.Join(st.Dir, "0101-000000.json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Load("0101-000000"); err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Errorf("Load invalid-UTF8 file = %v, want corrupt", err)
	}
}

func TestValidateDirUnicodeSpaceRelative(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	s := &Session{ID: "0101-000000", Backend: "ssh", Dir: "\u00a0relative"}
	if err := st.Save(s); err == nil {
		t.Error("Save accepted NBSP-prefixed relative dir")
	}
}

// A cache path may hold any byte on the command line, and JSON would store U+FFFD for one that is
// not UTF-8: a later cache-save would then look for another directory and save nothing.
func TestSaveRejectsInvalidUTF8CachePath(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	s := &Session{ID: "0101-000000", Backend: "ssh", CachePaths: []string{"~/ok", "~/caf\xe9"}}
	if err := st.SaveNew(s); err == nil || !strings.Contains(err.Error(), "cache_paths") {
		got, lerr := st.Load(s.ID)
		t.Errorf("SaveNew = %v, stored %+v, %v", err, got, lerr)
	}
}
