# Hermetic, reproducible build: go.mod's `go` directive pins GOTOOLCHAIN; go.sum cannot drift;
# VCS/path metadata is stripped; CGO=0 matches release builds. Ambient settings are overridden:
# GOFLAGS, host GOOS/GOARCH (cross/release override), GOEXPERIMENT/GOINSECURE/GOAMD64/GOARM64/
# GODEBUG/GOFIPS140 cleared, GOWORK=off (blocks ambient/parent go.work), GOMODCACHE re-derived,
# LC_ALL=C/TZ=UTC for deterministic sort/dates. VERSION and LDFLAGS come only from CLI (`:=`
# ignores env). GOENV=off ignores `go env -w` (which overrides empty exports for unexported vars).
# GOROOT/GOTMPDIR are unexported so `go` resolves its own root and bogus env values fail nothing.
# GO111MODULE=on blocks GOPATH mode.
export GOENV := off
export GO111MODULE := on
unexport GOROOT
unexport GOTMPDIR
VERSION := dev
# -bindnow: full RELRO on PIE ELF (verified by scripts/makefile_pins_test.py).
LDFLAGS := -s -w -bindnow -X main.version=$(VERSION)
# Preflight before $(shell go ...): only `help` (or bare `make`) runs go-less;
# all other goals fail here naming the go.mod pin.
ifeq ($(filter-out help,$(MAKECMDGOALS)),)
# help-only: skip the missing-go error.
else
# Treat any nonzero `command -v` exit as missing (dash/sh can return 127).
ifneq ($(shell command -v go >/dev/null 2>&1; echo $$?),0)
$(error go not found on PATH; this repo pins Go $(shell sed -n 's/^go \([^ ]*\).*/\1/p' go.mod) in go.mod — install it (https://go.dev/dl/) and re-run; CONTRIBUTING.md lists all prerequisites)
endif
endif
GO_VERSION := $(shell sed -n 's/^go \([^ ]*\).*/\1/p' go.mod)
export GOTOOLCHAIN := go$(GO_VERSION)
# tailcat's official build-tags.txt (ReleaseTags for pinned tailcat; makefile-pins checks drift):
# omits unused tailscale.com features (~16% smaller binary, less surface). Passed via GOFLAGS
# so all go invocations share tags (plain `go test` omits them: larger, same behavior).
TAILCAT_TAGS := ts_omit_ace,ts_omit_acme,ts_omit_advertiseexitnode,ts_omit_advertiseroutes,ts_omit_appconnectors,ts_omit_aws,ts_omit_bird,ts_omit_cachenetmap,ts_omit_captiveportal,ts_omit_capture,ts_omit_cliconndiag,ts_omit_clientmetrics,ts_omit_clientupdate,ts_omit_cloud,ts_omit_colorable,ts_omit_completion,ts_omit_completion_scripts,ts_omit_conn25,ts_omit_connreject,ts_omit_debug,ts_omit_debugeventbus,ts_omit_debugportmapper,ts_omit_desktop_sessions,ts_omit_dns,ts_omit_dnsresolvecache,ts_omit_doctor,ts_omit_drive,ts_omit_exitnodehealth,ts_omit_favorites,ts_omit_flashappliance,ts_omit_health,ts_omit_hujsonconf,ts_omit_identityfederation,ts_omit_ipnbus,ts_omit_iptables,ts_omit_kube,ts_omit_linkspeed,ts_omit_linuxdnsfight,ts_omit_listenrawdisco,ts_omit_logtail,ts_omit_netlog,ts_omit_networkmanager,ts_omit_oauthkey,ts_omit_osrouter,ts_omit_outboundproxy,ts_omit_peerapiclient,ts_omit_peerapiserver,ts_omit_portlist,ts_omit_portmapper,ts_omit_posture,ts_omit_relayserver,ts_omit_remoteconfig,ts_omit_resolved,ts_omit_routecheck,ts_omit_runtimemetrics,ts_omit_sdnotify,ts_omit_serve,ts_omit_serviceclientprefs,ts_omit_synology,ts_omit_syslog,ts_omit_syspolicy,ts_omit_systray,ts_omit_taildrop,ts_omit_tailnetlock,ts_omit_tap,ts_omit_tpm,ts_omit_tundevstats,ts_omit_unixsocketidentity,ts_omit_useexitnode,ts_omit_usermetrics,ts_omit_useroutes,ts_omit_wakeonlan,ts_omit_webbrowser,ts_omit_webclient
# Additional unused features kept separate so TAILCAT_TAGS matches tailcat's build-tags.txt.
# sortie never uses tailcat's built-in SSH server or Linux D-Bus DNS manager.
# Kept enabled: useproxy (HTTP CONNECT proxies), bakedroots (CA fallback), gro (netstack coalescing).
EXTRA_OMIT_TAGS := ts_omit_dbus,ts_omit_ssh
export GOFLAGS := -mod=readonly -tags=$(TAILCAT_TAGS),$(EXTRA_OMIT_TAGS)
# Pin public proxy + sumdb (no `direct` fallback; empty bypass vars) so every machine builds
# identical go.sum-verified sources.
export GOPROXY := https://proxy.golang.org
export GOSUMDB := sum.golang.org
# Re-derive default GOMODCACHE ($GOPATH/pkg/mod) before exporting: an ambient pre-seeded cache
# bypasses go.sum re-hashing (`make build GOMODCACHE=/path` still overrides via CLI).
# Parse-time $(shell) sees ambient env, so blank startup-validated vars + GOROOT/GOWORK and pin
# GOTOOLCHAIN explicitly.
GOMODCACHE := $(shell GOAMD64= GOARM64= GODEBUG= GOEXPERIMENT= GOFIPS140= GOMODCACHE= GOROOT= GOTOOLCHAIN=go$(GO_VERSION) GOWORK=off GOENV=off go env GOMODCACHE 2>/dev/null)
# `help` (also the bare-`make` default) runs go-less, so an empty pin is fine there.
ifeq ($(filter-out help,$(MAKECMDGOALS)),)
else ifeq ($(GOMODCACHE),)
$(error cannot derive GOMODCACHE from `go env` (is go on PATH?))
endif
export GOMODCACHE := $(GOMODCACHE)
export GOPRIVATE :=
export GONOPROXY :=
export GONOSUMDB :=
export GOEXPERIMENT :=
export GOINSECURE :=
# Host GOOS/GOARCH from `go env` (blank = host); cross/release override per target. 2>/dev/null silences go-less `help`.
HOST_OS := $(shell GOAMD64= GOARM64= GODEBUG= GOEXPERIMENT= GOFIPS140= GOMODCACHE= GOROOT= GOTOOLCHAIN=go$(GO_VERSION) GOWORK=off GOENV=off GOOS= GOARCH= go env GOHOSTOS 2>/dev/null)
HOST_ARCH := $(shell GOAMD64= GOARM64= GODEBUG= GOEXPERIMENT= GOFIPS140= GOMODCACHE= GOROOT= GOTOOLCHAIN=go$(GO_VERSION) GOWORK=off GOENV=off GOOS= GOARCH= go env GOHOSTARCH 2>/dev/null)
export GOOS := $(HOST_OS)
export GOARCH := $(HOST_ARCH)
export CGO_ENABLED := 0
export LC_ALL := C
export TZ := UTC
# Blank means the toolchain default (v1 for amd64/arm64, no GODEBUG overrides, no FIPS
# backend). GOWORK=off ignores any ambient or parent go.work.
export GOAMD64 :=
export GOARM64 :=
export GODEBUG :=
export GOFIPS140 :=
export GOWORK := off
# Keep supplied SOURCE_DATE_EPOCH; default 0 for reproducible builds (unused under -buildvcs=false today).
ifeq ($(SOURCE_DATE_EPOCH),)
export SOURCE_DATE_EPOCH := 0
endif
ifeq ($(GO_VERSION),)
$(error cannot parse go version from go.mod (no `go X.Y.Z` line found; is go.mod present and unmodified?))
endif
# Older-local-Go hint: name the pin instead of leaving `go.mod requires go >= X`
# as the first error (missing Go already failed in the preflight). The
# command -v guard is belt-and-braces for shells whose command -v differs.
ifneq ($(filter-out help,$(MAKECMDGOALS)),)
ifeq ($(shell command -v go >/dev/null 2>&1; echo $$?),0)
LOCAL_GO := $(shell GOAMD64= GOARM64= GODEBUG= GOEXPERIMENT= GOFIPS140= GOMODCACHE= GOROOT= GOWORK=off GOENV=off GOTOOLCHAIN=local go version 2>/dev/null | sed -n 's/.*go\([0-9.]*\).*/\1/p')
ifneq ($(LOCAL_GO),)
# Version compare in awk: BSD sort (stock macOS, a claimed platform) has no -V.
LOCAL_OLDER := $(shell awk -v a='$(LOCAL_GO)' -v b='$(GO_VERSION)' 'BEGIN{n=split(a,x,"."); m=split(b,y,"."); if(m>n)n=m; for(i=1;i<=n;i++){u=(i in x)?x[i]+0:0; v=(i in y)?y[i]+0:0; if(u<v){print 1; exit} if(u>v){print 0; exit}} print 0}')
ifeq ($(LOCAL_OLDER),1)
$(warning local Go $(LOCAL_GO) is older than the go.mod pin $(GO_VERSION); if GOTOOLCHAIN=local blocks the auto-download, install Go $(GO_VERSION) (see CONTRIBUTING.md Prerequisites) or unset GOTOOLCHAIN)
endif
endif
endif
endif
# `make release` without VERSION fails at parse time, not after check+race.
ifneq ($(filter release,$(MAKECMDGOALS)),)
ifeq ($(VERSION),dev)
$(error make release: VERSION is required (e.g. make release VERSION=0.1.0); the default 'dev' would silently name every asset sortie_dev_* and stamp the binary dev — CI passes the tag-stripped version)
endif
endif
SCRATCH := $(CURDIR)/.scratch
# Keep test tempdirs outside repo tree (so git discovery sees "outside repo"); strip trailing
# slash (macOS TMPDIR) to avoid // breaking $HOME path comparisons.
TEST_TMP := $(patsubst %/,%,$(if $(TMPDIR),$(TMPDIR),$(if $(TEMP),$(TEMP),$(if $(TMP),$(TMP),/tmp))))/sortie-test-tmp
# `cross` build sink: Windows lacks /dev/null.
ifeq ($(OS),Windows_NT)
NULL_BIN := NUL
else
NULL_BIN := /dev/null
endif
# Isolate tests from user ~/.gitconfig (gpgSign/init.templateDir; git <2.32 ignores) and http_proxy.
TEST_ENV := TMPDIR=$(TEST_TMP) GIT_CONFIG_GLOBAL=/dev/null no_proxy=127.0.0.1,localhost,::1
PKG ?=
# Empty by default so `make test-one` without PKG fails instead of running the whole suite.
RUN ?=

.PHONY: build build-agent check check-docs cross fmt help race test test-one release vuln

# Bare `make` lists the targets instead of building, so a fresh clone
# discovers them; as the only go-less goal it works before Go is installed.
.DEFAULT_GOAL := help

help:
	@echo "make build      build binary to .scratch/sortie"
	@echo "make build-agent build opt-in guest helper to .scratch/sortie-agent"
	@echo "make fmt        gofmt -s -w cmd internal"
	@echo "make test       run all tests uncached (TMPDIR outside the tree, see TEST_TMP)"
	@echo "make test-one   one package/test: make test-one PKG=./internal/ntfy RUN=TestWaitAddress"
	@echo "make race       tests under -race (needs a C compiler; nightly CI, not part of check)"
	@echo "make check      full CI gate (timed): gofmt -s, go vet, go fix -diff, mod tidy, shellcheck, workflow-shell, py-compile, docs, tests, test-collection, SBOM LF, makefile-pins, changelog self-check"
	@echo "make check-docs check local links, diagram SVGs and generated CLI reference"
	@echo "make cross      vet+build the CI cross matrix (release targets + windows/amd64)"
	@echo "make vuln       reachable-vuln scan (pinned govulncheck; nightly CI, not in check)"
	@echo "make release    build dist/ binaries for VERSION (as CI does on a tag): make release VERSION=0.1.0"

build:
	mkdir -p $(SCRATCH)
	go build -trimpath -buildvcs=false -buildmode=pie -ldflags '$(LDFLAGS)' -o $(SCRATCH)/sortie ./cmd/sortie

build-agent:
	mkdir -p $(SCRATCH)
	go build -trimpath -buildvcs=false -buildmode=pie -ldflags '$(LDFLAGS)' -o $(SCRATCH)/sortie-agent ./cmd/sortie-agent

fmt:
	gofmt -s -w cmd internal

# Runs uncached `go test -v` to $(SCRATCH)/test-output.txt (CI artifact), prints elapsed monotonic
# time (via python3, required upfront), top 10 slowest tests, and skips (listing `[no test files]`
# separately; unanchored greps include subtests).
test:
	@command -v python3 >/dev/null || { echo "make test: python3 not found on PATH; the timing/skip summary runs python3 (see CONTRIBUTING.md Prerequisites), install it and re-run" >&2; exit 1; }
	mkdir -p $(SCRATCH) $(TEST_TMP)
	@start=$$(python3 -c 'import time; print(int(time.monotonic()))'); \
	$(TEST_ENV) SORTIE_GENERATE_REFERENCE=0 go test -v -count=1 ./... > $(SCRATCH)/test-output.txt 2>&1; ec=$$?; \
	cat $(SCRATCH)/test-output.txt; \
	echo "--- gate timing ---"; \
	if [ $$ec -ne 0 ]; then echo "test: $$(( $$(python3 -c 'import time; print(int(time.monotonic()))') - start ))s (FAILED) (go test -v -count=1 ./...)"; else echo "test: $$(( $$(python3 -c 'import time; print(int(time.monotonic()))') - start ))s (go test -v -count=1 ./...)"; fi; \
	echo "--- slowest tests ---"; \
	grep -E -- '--- (PASS|FAIL|SKIP):' $(SCRATCH)/test-output.txt | sed 's/.*(\([0-9.]*\)s).*/\1 &/' | sort -nr | head -n 10 | cut -d' ' -f2-; \
	grep -qE -- '--- (PASS|FAIL|SKIP):' $(SCRATCH)/test-output.txt || echo "(no per-test result lines; suite produced no test times)"; \
	echo "--- skips (--- SKIP lines; [no test files] packages listed separately) ---"; \
	grep -E -- '--- SKIP' $(SCRATCH)/test-output.txt || echo "(no --- SKIP lines)"; \
	grep -E -- 'no test files' $(SCRATCH)/test-output.txt || echo "(every package has tests)"; \
	exit $$ec

test-one:
	@test -n "$(PKG)" || { echo "make test-one: PKG is required (e.g. make test-one PKG=./internal/ntfy RUN=TestWaitAddress); without it go test would run the whole suite — use 'make test' for that" >&2; exit 1; }
	@test -n "$(RUN)" || { echo "make test-one: RUN is empty; running all tests in $(PKG) (set RUN=TestName to run one test)"; }
	mkdir -p $(TEST_TMP)
	@out=$$($(TEST_ENV) go test $(PKG) -run '$(RUN)' -v -count=1 2>&1); ec=$$?; \
	printf '%s\n' "$$out"; \
	if [ $$ec -eq 0 ] && [ -n "$(RUN)" ] && ! printf '%s\n' "$$out" | grep -qE -- '^(=== RUN|--- (PASS|FAIL|SKIP):) '; then \
		echo "make test-one: no test matched RUN='$(RUN)' in $(PKG) (go test passed with nothing run); check the test name" >&2; ec=1; \
	fi; \
	exit $$ec

# Race-detector suite (needs CGO; shipped binary stays CGO_ENABLED=0). Nightly CI + `make release`
# only (~3x cost, excluded from `check`); same output/timing format as `test` into race-output.txt.
race:
	@command -v python3 >/dev/null || { echo "make race: python3 not found on PATH; the timing/skip summary runs python3 (see CONTRIBUTING.md Prerequisites), install it and re-run" >&2; exit 1; }
	@command -v gcc >/dev/null 2>&1 || command -v cc >/dev/null 2>&1 || command -v clang >/dev/null 2>&1 || { echo "make race: no C compiler on PATH (gcc/cc/clang); install one (apt install build-essential, or xcode-select --install) and re-run" >&2; exit 1; }
	mkdir -p $(SCRATCH) $(TEST_TMP)
	@start=$$(python3 -c 'import time; print(int(time.monotonic()))'); \
	$(TEST_ENV) CGO_ENABLED=1 go test -v -race -count=1 ./... > $(SCRATCH)/race-output.txt 2>&1; ec=$$?; \
	cat $(SCRATCH)/race-output.txt; \
	echo "--- gate timing ---"; \
	if [ $$ec -ne 0 ]; then echo "race: $$(( $$(python3 -c 'import time; print(int(time.monotonic()))') - start ))s (FAILED) (go test -v -race -count=1 ./...)"; else echo "race: $$(( $$(python3 -c 'import time; print(int(time.monotonic()))') - start ))s (go test -v -race -count=1 ./...)"; fi; \
	echo "--- slowest tests (race) ---"; \
	grep -E -- '--- (PASS|FAIL|SKIP):' $(SCRATCH)/race-output.txt | sed 's/.*(\([0-9.]*\)s).*/\1 &/' | sort -nr | head -n 10 | cut -d' ' -f2-; \
	grep -qE -- '--- (PASS|FAIL|SKIP):' $(SCRATCH)/race-output.txt || echo "(no per-test result lines; suite produced no test times)"; \
	echo "--- skips (race; --- SKIP lines; [no test files] packages separately) ---"; \
	grep -E -- '--- SKIP' $(SCRATCH)/race-output.txt || echo "(no --- SKIP lines)"; \
	grep -E -- 'no test files' $(SCRATCH)/race-output.txt || echo "(every package has tests)"; \
	exit $$ec

# Reachable-CVE scan over the shipped build-tagged set using go.sum-pinned govulncheck (internal/tools).
# Needs network (vuln DB): nightly CI + manual, not in hermetic `check`.
vuln:
	GOFLAGS="-mod=readonly -tags=$(TAILCAT_TAGS),$(EXTRA_OMIT_TAGS)" go run golang.org/x/vuln/cmd/govulncheck ./...

# Full host gate: fast lint first (gofmt on cmd/internal only, plain `go vet` to keep all default
# analyzers, `go fix -diff`, `go mod tidy -diff`, shellcheck --norc -S style + optional checks,
# extra unassigned/double-bracket pass on scripts/*.sh only, workflow-shell, py-compile on
# scripts+remote, docs), then tests, then python checks (test-collection, SBOM LF, makefile-pins,
# changelog) with PYTHONWARNINGS=error. Steps run in disjoint parallel batches with buffered logs
# printed in fixed order and monotonic timings; killed/missing-result steps fail.
# require-variable-braces stays off; add-default-case requires explicit *) arms.
check:
	@command -v shellcheck >/dev/null || { echo "make check: shellcheck not found on PATH; install it (apt install shellcheck, or brew install shellcheck) and re-run" >&2; exit 1; }
	@command -v python3 >/dev/null || { echo "make check: python3 not found on PATH; install it (apt install python3, or brew install python3) and re-run (needed for the SBOM LF test at the end of this gate)"; exit 1; }
	@python3 -c 'import sys; sys.exit(0 if sys.version_info >= (3, 10) else 1)' || { echo "make check: python3 is older than 3.10 (this repo's gate scripts require 3.10+; see CONTRIBUTING.md Prerequisites); install a newer python3 and re-run" >&2; exit 1; }
	@command -v git >/dev/null || { echo "make check: git not found on PATH; install it (apt install git, or brew install git) and re-run (tests shell out to it)"; exit 1; }
	@check_start=$$(python3 -c 'import time; print(int(time.monotonic()))'); start=$$check_start; \
	echo "--- gate timing ---"; \
	fmtout=$$(gofmt -s -l cmd internal 2>&1); fmt_ec=$$?; if [ $$fmt_ec -ne 0 ] || [ -n "$$fmtout" ]; then printf '%s\n' "$$fmtout"; echo "gofmt: $$(( $$(python3 -c 'import time; print(int(time.monotonic()))') - start ))s (FAILED)"; exit 1; fi; \
	echo "gofmt: $$(( $$(python3 -c 'import time; print(int(time.monotonic()))') - start ))s"; \
	mkdir -p $(SCRATCH); gd=$(SCRATCH)/.gate.$$$$; mkdir -p "$$gd"; trap 'rm -rf "$$gd"' EXIT; \
	gate_run() { _n=$$1; shift; _s=$$(python3 -c 'import time; print(int(time.monotonic()))'); "$$@" >"$$gd/$$_n.out" 2>&1; _e=$$?; echo "$$(( $$(python3 -c 'import time; print(int(time.monotonic()))') - _s )) $$_e" >"$$gd/$$_n.res"; }; \
	gate_wait() { failed=0; for spec in $$1; do _n=$${spec%%:*}; _p=$${spec##*:}; wait $$_p; _d=0; _e=1; read _d _e <"$$gd/$$_n.res" || :; cat "$$gd/$$_n.out"; if [ $$_e -ne 0 ]; then echo "$$_n: $${_d}s (FAILED)"; failed=1; else echo "$$_n: $${_d}s"; fi; done; [ $$failed -eq 0 ]; }; \
	pids=""; \
	( gate_run vet go vet ./... ) & pids="$$pids vet:$$!"; \
	( gate_run go-fix go fix -diff ./... ) & pids="$$pids go-fix:$$!"; \
	( gate_run mod-tidy go mod tidy -diff ) & pids="$$pids mod-tidy:$$!"; \
	( gate_run shellcheck shellcheck --norc -S style --enable=check-extra-masked-returns,check-set-e-suppressed,avoid-nullary-conditions,deprecate-which,quote-safe-variables,add-default-case internal/remote/*.sh scripts/*.sh ) & pids="$$pids shellcheck:$$!"; \
	( gate_run workflow-shell env PYTHONWARNINGS=error python3 scripts/check_workflow_shell.py ) & pids="$$pids workflow-shell:$$!"; \
	( gate_run shellcheck-unassigned shellcheck --norc -S style --enable=check-unassigned-uppercase,require-double-brackets scripts/*.sh ) & pids="$$pids shellcheck-unassigned:$$!"; \
	( gate_run py-compile env PYTHONWARNINGS=error python3 -m py_compile scripts/*.py internal/remote/*.py ) & pids="$$pids py-compile:$$!"; \
	( gate_run docs env PYTHONWARNINGS=error python3 scripts/check_docs.py ) & pids="$$pids docs:$$!"; \
	( gate_run docs-test env PYTHONWARNINGS=error python3 scripts/check_docs_test.py ) & pids="$$pids docs-test:$$!"; \
	gate_wait "$$pids" || exit 1; \
	$(MAKE) test || exit 1; \
	pids=""; clver=$$(sed -n 's/^## \([0-9][0-9]*\.[0-9][0-9]*\.[0-9][0-9]*\)$$/\1/p' CHANGELOG.md | head -n 1); \
	( gate_run test-collection env PYTHONWARNINGS=error python3 scripts/check_test_collection.py ) & pids="$$pids test-collection:$$!"; \
	( gate_run test-collection-test env PYTHONWARNINGS=error python3 scripts/check_test_collection_test.py ) & pids="$$pids test-collection-test:$$!"; \
	( gate_run sbom-lf env PYTHONWARNINGS=error python3 scripts/make_sbom_lf_test.py ) & pids="$$pids sbom-lf:$$!"; \
	( gate_run makefile-pins env PYTHONWARNINGS=error python3 scripts/makefile_pins_test.py ) & pids="$$pids makefile-pins:$$!"; \
	( gate_run changelog env PYTHONWARNINGS=error python3 scripts/check_changelog.py "$$clver" ) & pids="$$pids changelog:$$!"; \
	gate_wait "$$pids" || exit 1; \
	echo "check total: $$(( $$(python3 -c 'import time; print(int(time.monotonic()))') - check_start ))s (measured monotonic clock, first step to last, including the test re-invocation)"

# Matches ci.yml cross: parallel vet, fix-diff, and build (with release LDFLAGS, VERSION=dev)
# across release targets + windows/amd64; dumps buffered logs on failure/kill.
cross:
	@command -v python3 >/dev/null || { echo "make cross: python3 not found on PATH; the per-target timing summary runs python3 (see CONTRIBUTING.md Prerequisites), install it and re-run" >&2; exit 1; }
	@mkdir -p $(SCRATCH); gd=$(SCRATCH)/.cross.$$$$; mkdir -p "$$gd"; trap 'rm -rf "$$gd"' EXIT; \
	pids=""; \
	for p in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do \
	  n=$$(printf '%s' "$$p" | tr '/' '_'); \
	  ( _s=$$(python3 -c 'import time; print(int(time.monotonic()))'); \
	    CGO_ENABLED=0 GOOS=$${p%/*} GOARCH=$${p#*/} go vet ./... >"$$gd/$$n.out" 2>&1 && \
	    CGO_ENABLED=0 GOOS=$${p%/*} GOARCH=$${p#*/} go fix -diff ./... >>"$$gd/$$n.out" 2>&1 && \
	    CGO_ENABLED=0 GOOS=$${p%/*} GOARCH=$${p#*/} go build -trimpath -buildvcs=false -buildmode=pie -ldflags '$(LDFLAGS)' -o "$$gd/bin.$$n" ./cmd/sortie >>"$$gd/$$n.out" 2>&1 && \
	    CGO_ENABLED=0 GOOS=$${p%/*} GOARCH=$${p#*/} go build -trimpath -buildvcs=false -buildmode=pie -ldflags '$(LDFLAGS)' -o "$$gd/agent.$$n" ./cmd/sortie-agent >>"$$gd/$$n.out" 2>&1; \
	    _e=$$?; echo "$$(( $$(python3 -c 'import time; print(int(time.monotonic()))') - _s )) $$_e" >"$$gd/$$n.res" ) & \
	  pids="$$pids $$n:$$!"; \
	done; \
	failed=0; \
	for spec in $$pids; do _n=$${spec%%:*}; _p=$${spec##*:}; wait $$_p; _d=0; _e=1; read _d _e <"$$gd/$$_n.res" || :; if [ $$_e -ne 0 ]; then cat "$$gd/$$_n.out"; echo "cross $$_n: $${_d}s (FAILED)"; failed=1; else echo "cross $$_n: $${_d}s"; fi; done; \
	[ $$failed -eq 0 ]

# Builds dist/ release assets concurrently (plus `race`, SBOM, THIRD-PARTY-LICENSES.txt, and
# LC_ALL=C-sorted checksums.txt via sha256sum or macOS/BSD shasum -a 256 as `update` expects).
release: check
	$(MAKE) race
	rm -rf dist && mkdir -p dist
	@mkdir -p $(SCRATCH); gd=$(SCRATCH)/.release.$$$$; mkdir -p "$$gd"; trap 'rm -rf "$$gd"' EXIT; \
	pids=""; \
	for p in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do \
	  n=$$(printf '%s' "$$p" | tr '/' '_'); \
	  ( GOOS=$${p%/*} GOARCH=$${p#*/} go build -trimpath -buildvcs=false -buildmode=pie -ldflags '$(LDFLAGS)' \
	      -o "dist/sortie_$(VERSION)_$${p%/*}_$${p#*/}" ./cmd/sortie >"$$gd/$$n.out" 2>&1; \
	    echo $$? >"$$gd/$$n.ec" ) & \
	  pids="$$pids $$n:$$!"; \
	done; \
	failed=0; \
	for spec in $$pids; do _n=$${spec%%:*}; _p=$${spec##*:}; wait $$_p; _e=1; read _e <"$$gd/$$_n.ec" || :; if [ $$_e -ne 0 ]; then cat "$$gd/$$_n.out"; echo "release $$_n: (FAILED)"; failed=1; fi; done; \
	[ $$failed -eq 0 ]
	cp LICENSE dist/LICENSE
	@command -v python3 >/dev/null || { echo "make release: python3 not found on PATH; install it (apt install python3, or brew install python3) and re-run" >&2; exit 1; }
	@python3 -c 'import sys; sys.exit(0 if sys.version_info >= (3, 10) else 1)' || { echo "make release: python3 is older than 3.10 (scripts/make-sbom.py requires 3.10+; see CONTRIBUTING.md Prerequisites); install a newer python3 and re-run" >&2; exit 1; }
	PYTHONWARNINGS=error python3 scripts/make-sbom.py dist/sortie_$(VERSION).cdx.json dist/THIRD-PARTY-LICENSES.txt $(VERSION)
	cd dist && if command -v sha256sum >/dev/null; then sha256sum $$(printf '%s\n' LICENSE THIRD-PARTY-LICENSES.txt sortie_* | LC_ALL=C sort) > checksums.txt; else shasum -a 256 $$(printf '%s\n' LICENSE THIRD-PARTY-LICENSES.txt sortie_* | LC_ALL=C sort) > checksums.txt; fi

check-docs:
	PYTHONWARNINGS=error python3 scripts/check_docs.py
	PYTHONWARNINGS=error python3 scripts/check_docs_test.py
	SORTIE_GENERATE_REFERENCE=0 go test -count=1 -run '^TestCommandReference$$' ./internal/cli

.PHONY: reference
reference:
	SORTIE_GENERATE_REFERENCE=1 go test -count=1 -run '^TestCommandReference$$' ./internal/cli
