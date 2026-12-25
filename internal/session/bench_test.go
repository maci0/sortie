package session

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func seedBenchStore(b *testing.B, n int) (Store, []string, string) {
	b.Helper()
	root := b.TempDir()
	st := Store{Dir: filepath.Join(root, "sessions")}
	repos := make([]string, 3)
	for i := range repos {
		repos[i] = filepath.Join(root, fmt.Sprintf("repo-%d", i))
		if err := os.MkdirAll(repos[i], 0o700); err != nil {
			b.Fatal(err)
		}
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ids := make([]string, n)
	for i := range n {
		t := base.Add(time.Duration(i) * time.Second)
		id := NewID(t)
		ids[i] = id
		repo := repos[i%len(repos)]
		s := &Session{
			ID:        id,
			Name:      fmt.Sprintf("run-%04d", i),
			Backend:   "ssh",
			Transport: TransportSSH,
			Addr:      "127.0.0.1:22",
			Branch:    "main",
			Base:      "0123456789abcdef0123456789abcdef01234567",
			Repo:      "maci0/sortie",
			Dir:       repo,
			Workdir:   "~/.sortie/" + id + "/sortie",
			Args:      []string{"--fast"},
			Created:   t,
		}
		if err := st.Save(s); err != nil {
			b.Fatal(err)
		}
	}
	return st, ids, repos[0]
}

func BenchmarkLoad(b *testing.B) {
	st, ids, _ := seedBenchStore(b, 1)
	id := ids[0]
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := st.Load(id); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkList100(b *testing.B)  { benchList(b, 100) }
func BenchmarkList1000(b *testing.B) { benchList(b, 1000) }

func benchList(b *testing.B, n int) {
	st, _, _ := seedBenchStore(b, n)
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		all, err := st.List()
		if err != nil || len(all) != n {
			b.Fatalf("len=%d err=%v", len(all), err)
		}
	}
}

func BenchmarkResolve100(b *testing.B)  { benchResolve(b, 100) }
func BenchmarkResolve1000(b *testing.B) { benchResolve(b, 1000) }

func benchResolve(b *testing.B, n int) {
	st, _, repo := seedBenchStore(b, n)
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := st.Resolve("", repo); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkValidID(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if !ValidID("20261225-144500") {
			b.Fatal("expected valid")
		}
	}
}
