package gitrepo

import (
	"os"
	"strings"
)

// sanitizedGitEnv returns os.Environ() without GIT_CONFIG and
// GIT_CONFIG_COUNT/KEY_*/VALUE_*/PARAMETERS: planted env config overrides repo
// config unseen by the repo listing: an env-only driver escapes driver
// enumeration, and env can redefine remote.origin.url (session's config read,
// RepoOfDir). GIT_CONFIG names the one file `git config` reads, and only that
// command, so the listing would miss the drivers other commands run. Kept:
// GIT_CONFIG_GLOBAL/SYSTEM/NOSYSTEM (operator configuration, e.g. a global
// url.insteadOf the remote lookup legitimately applies) and repo-selection
// vars (GIT_DIR and peers: the caller chose that repo, and the listing reads
// it). With nothing to strip it returns the environ copy unfiltered; callers
// only set c.Env and never mutate the slice.
func sanitizedGitEnv() []string {
	env := os.Environ()
	strip := false
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if asciiFoldEq(k, "GIT_CONFIG") || asciiFoldEq(k, "GIT_CONFIG_COUNT") || asciiFoldEq(k, "GIT_CONFIG_PARAMETERS") ||
			asciiFoldHasPrefix(k, "GIT_CONFIG_KEY_") || asciiFoldHasPrefix(k, "GIT_CONFIG_VALUE_") {
			strip = true
			break
		}
	}
	if !strip {
		return env
	}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		// ASCII-only fold (see asciiFoldEq).
		switch {
		case asciiFoldEq(k, "GIT_CONFIG"), asciiFoldEq(k, "GIT_CONFIG_COUNT"), asciiFoldEq(k, "GIT_CONFIG_PARAMETERS"):
			continue
		case asciiFoldHasPrefix(k, "GIT_CONFIG_KEY_"), asciiFoldHasPrefix(k, "GIT_CONFIG_VALUE_"):
			continue
		}
		out = append(out, kv)
	}
	return out
}

// asciiFoldEq reports ASCII-only case-insensitive equality against an
// uppercase want, without allocating: env names are protocol tokens, so
// Unicode folding (strings.EqualFold, strings.ToUpper: ß≈ss, İ≈i̇) must not
// invent a match git's ASCII folding would not make.
func asciiFoldEq(s, want string) bool {
	if len(s) != len(want) {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'a' <= c && c <= 'z' {
			c -= 'a' - 'A'
		}
		if c != want[i] {
			return false
		}
	}
	return true
}

func asciiFoldHasPrefix(s, want string) bool {
	if len(s) < len(want) {
		return false
	}
	return asciiFoldEq(s[:len(want)], want)
}
