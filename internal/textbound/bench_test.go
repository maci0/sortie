package textbound

import (
	"os"
	"path/filepath"
	"testing"
)

func BenchmarkASCIIFastPaths(b *testing.B) {
	home := filepath.Join(os.TempDir(), "bench-home-user")
	b.Setenv("HOME", home)
	clean := "fatal: failed to dial remote host 10.0.0.1:22: connection refused (timeout after 30s)"
	path := filepath.Join(home, ".sortie", "1207-163522", "microagent.toml")
	nonHomePath := "/var/log/sortie/sessions/1207-163522/run.log"
	raw := []byte(clean)
	envTok := "  https://api.example.com/v1  "
	unicodeText := "fatal: cannot change to '/tmp/cafe\u0301/proj': No such file"

	b.Run("Snippet/ascii", func(b *testing.B) {
		for b.Loop() {
			_ = Snippet(clean)
		}
	})
	b.Run("SingleLine/ascii", func(b *testing.B) {
		for b.Loop() {
			_ = SingleLine(clean)
		}
	})
	b.Run("HasControl/ascii", func(b *testing.B) {
		for b.Loop() {
			_ = HasControl(clean)
		}
	})
	b.Run("HasVariationSelector/ascii", func(b *testing.B) {
		for b.Loop() {
			_ = HasVariationSelector(clean)
		}
	})
	b.Run("TrimEnvToken/ascii", func(b *testing.B) {
		for b.Loop() {
			_ = TrimEnvToken(envTok)
		}
	})
	b.Run("TruncateBytes/ascii", func(b *testing.B) {
		for b.Loop() {
			_ = TruncateBytes(raw, 40)
		}
	})
	b.Run("RedactHome/ascii_miss", func(b *testing.B) {
		for b.Loop() {
			_ = RedactHome(clean)
		}
	})
	b.Run("RedactHome/ascii_hit", func(b *testing.B) {
		for b.Loop() {
			_ = RedactHome(path)
		}
	})
	b.Run("RedactHome/unicode", func(b *testing.B) {
		for b.Loop() {
			_ = RedactHome(unicodeText)
		}
	})
	b.Run("DisplayPath/ascii_home", func(b *testing.B) {
		for b.Loop() {
			_ = DisplayPath(path)
		}
	})
	b.Run("DisplayPath/ascii_other", func(b *testing.B) {
		for b.Loop() {
			_ = DisplayPath(nonHomePath)
		}
	})
}
