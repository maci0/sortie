package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/textbound"
)

func init() {
	addCommand((*App).lockProfile, "lock PROFILE", "Print a Compose lock for a script profile.", "lock bench", "read_only",
		[]schemaArg{{Name: "PROFILE", Type: "string", Required: true, Description: "built-in script profile or path to a custom script"}}, str("profile_lock"))
}

func (a *App) lockProfile(_ context.Context, args []string) error {
	if len(args) != 1 {
		return usageErrf("lock expects one script profile or path")
	}
	name, file := args[0], ""
	switch {
	case strings.ContainsAny(name, "/"+string(os.PathSeparator)):
		name, file = remote.ProfileCustom, name
	case name == remote.ProfileGauntlet || name == remote.ProfileShell:
		return usageErrf("%s has no script; lock applies to script profiles or a path containing /", name)
	case name == remote.ProfileCustom || !remote.KnownProfile(name):
		scriptProfiles := slices.DeleteFunc(launchProfiles(), func(p string) bool {
			return p == remote.ProfileGauntlet || p == remote.ProfileShell
		})
		if near := closest(name, scriptProfiles); near != "" {
			return usageErrf("unknown script profile; did you mean %q?", near)
		}
		return usageErrf("lock expects a script profile or a path to a script (containing /)")
	}
	script, err := loadProfileScript(name, file)
	if err != nil {
		return err
	}
	sum := profileDigest(name, script)
	if a.json {
		return a.emit(map[string]string{"profile_lock": sum})
	}
	_, err = fmt.Fprintf(a.Out, "profile_lock: %q\n", sum)
	return err
}

func loadProfileScript(name, file string) ([]byte, error) {
	if name == remote.ProfileCustom {
		b, err := readLocalFile(file)
		if err != nil {
			return nil, fmt.Errorf("profile script: %w", err)
		}
		if !bytes.HasPrefix(b, []byte("#!")) {
			return nil, fmt.Errorf("profile script %s: no #! line; the machine runs it through its interpreter", textbound.DisplayPath(file))
		}
		return b, nil
	}
	b, ok := remote.ProfileScript(name)
	if !ok {
		return nil, fmt.Errorf("profile %s has no script", name)
	}
	return b, nil
}

func profileDigest(name string, script []byte) string {
	h := sha256.New()
	h.Write([]byte(name + "\x00"))
	h.Write(script)
	return hex.EncodeToString(h.Sum(nil))
}

func verifyProfileLock(name, lock string, script []byte) error {
	if lock == "" {
		return nil
	}
	if len(lock) != sha256.Size*2 || strings.ContainsFunc(lock, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f')
	}) {
		return usageErrf("profile_lock must be a lowercase SHA-256 digest")
	}
	if profileDigest(name, script) != lock {
		return usageErrf("profile_lock checksum mismatch for %s", name)
	}
	return nil
}
