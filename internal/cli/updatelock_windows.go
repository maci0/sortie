//go:build windows

package cli

import "context"

// lockInstallDir is unreachable on Windows: replaceFileAt refuses self-update there before locking.
func lockInstallDir(context.Context, string) (func(), error) { return func() {}, nil }
