#!/usr/bin/env bash
# Reports an address from the VM's own scripts to a launcher over tailcat's public relays, on this host.
set -euo pipefail
cd "$(dirname -- "${BASH_SOURCE[0]}")/../.."

tags=$(sed -n 's/^TAILCAT_TAGS := //p' Makefile)
SORTIE_E2E_RENDEZVOUS=1 go test -tags="$tags" -run '^TestTailcatRendezvousLive$' -timeout=150s -count=1 -v ./internal/backend
