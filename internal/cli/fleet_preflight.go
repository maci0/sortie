package cli

import (
	"context"
	"fmt"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

func (a *App) preflightFleet(ctx context.Context, jobs []job, dry bool) error {
	names := map[string]bool{}
	if !dry {
		all, err := a.Store.List()
		if err != nil {
			return err
		}
		for _, s := range all {
			names[s.Name] = true
			for _, j := range jobs {
				if j.reconcile && composeMember(j, s) {
					names[j.run.name] = true
				}
			}
		}
	}

	var downloads []string
	sshUploads := map[backend.Backend][]string{}
	for i, j := range jobs {
		f := j.run
		target := fleetTarget(j, i)
		if f.name != "" && names[f.name] {
			return usageErrf("%s: duplicate or occupied session name", target)
		}
		names[f.name] = true
		b, err := backend.New(f.backend, f.options())
		if err != nil {
			return usageErrf("%s: %s", target, err)
		}
		if err := validateFleetConfig(f, b.Cloud(), dry); err != nil {
			return fmt.Errorf("%s: %w", target, err)
		}
		var uploads []string
		if f.backend == "ssh" {
			uploads = sshUploads[b]
		}
		for _, t := range f.uploads {
			p, err := fleetRemotePath(t.remote)
			if err != nil {
				return fmt.Errorf("%s upload: %w", target, err)
			}
			for _, prev := range uploads {
				if p == prev || strings.HasPrefix(p, prev+"/") || strings.HasPrefix(prev, p+"/") {
					return usageErrf("%s: overlapping upload destinations", target)
				}
			}
			uploads = append(uploads, p)
			if err = pack(ctx, nil, t.local, true); err != nil {
				return fmt.Errorf("%s upload: %w", target, textbound.RedactFSErr(err))
			}
		}
		if f.backend == "ssh" {
			sshUploads[b] = uploads
		}
		for _, t := range j.downloads {
			if _, err := fleetRemotePath(t.remote); err != nil {
				return fmt.Errorf("%s download: %w", target, err)
			}
			p, err := filepath.Abs(t.local)
			if err != nil {
				return err
			}
			for _, prev := range downloads {
				if within(p, prev) || within(prev, p) {
					return usageErrf("%s: overlapping download destinations", target)
				}
			}
			downloads = append(downloads, p)
		}
	}
	return ctx.Err()
}

func fleetRemotePath(p string) (string, error) {
	p = path.Clean(p)
	if slices.Contains([]string{".", "..", "/", "~"}, p) || path.Base(p) == ".." {
		return "", usageErrf("specify a remote file or subdirectory")
	}
	// Login-relative and ~/ paths share an upload destination.
	return strings.TrimPrefix(p, "~/"), nil
}

func within(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	return err == nil && filepath.IsLocal(rel)
}

func validateFleetConfig(f runFlags, cloud, dry bool) error {
	if err := vm.KeyPathErr(); err != nil {
		return err
	}
	if !cloud {
		if err := vm.AgentSockErr(); err != nil {
			return err
		}
	}
	l := launch{flags: f}
	if f.profile == "" {
		if err := l.readEnvFile(); err != nil {
			return err
		}
		if _, err := cacheDir(); err != nil {
			return err
		}
	} else if err := l.readProfile(); err != nil {
		return err
	}
	if !dry {
		var binaries []string
		switch f.backend {
		case "agy":
			binaries = []string{"agy", "tmux"}
		case "provider":
			binaries = []string{backend.ProviderBinary(f.provider)}
		}
		for _, bin := range binaries {
			if _, err := exec.LookPath(bin); err != nil {
				return fmt.Errorf("%s: %w", bin, err)
			}
		}
	}
	return nil
}
