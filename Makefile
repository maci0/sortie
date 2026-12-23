# Hermetic, reproducible build. go.mod's `go` directive is the single toolchain pin (GOTOOLCHAIN
# derives from it below, so a go.mod bump moves every build); go.sum may not drift; VCS and
# build-path noise is stripped (vcs.revision/vcs.time/vcs.modified/pseudo-version vary with
# commit, dirty tree or checkout path). CGO off matches the release build, so `make build`
# never yields a dynamically linked binary. No ambient setting may change the binary or skip
# verification: GOFLAGS is replaced; GOOS/GOARCH are pinned to the host (cross/release set
# them per target); GOEXPERIMENT/GOINSECURE are emptied; GOAMD64/GOARM64 (codegen), GODEBUG
# (runtime defaults), GOFIPS140 (crypto backend) and GOWORK (a go.work, even in a parent dir,
# adds `use`/`replace` directives and modules absent from go.sum) are pinned below; GOMODCACHE
# is re-derived (see its definition); LC_ALL=C/TZ=UTC pin sort and dates in glue.
# VERSION and LDFLAGS come only from the command line (`make release VERSION=x`): `?=` would
# let an environment VERSION leak into `make build`, and an environment LDFLAGS could redo
# flags (`override` would be needed to beat an environment value).
# GOENV=off ignores the per-user `go env -w` file, which exported empty values do NOT beat for
# variables not exported here (a file GOAMD64=v3 retargeted codegen despite
# `export GOAMD64 :=`); it also covers variables never named here.
# GOROOT/GOTMPDIR are unexported, not pinned: go resolves its root from the executable
# (including a GOTOOLCHAIN-downloaded tree), and an ambient GOROOT=/bogus or
# GOTMPDIR=/nonexistent would fail every recipe. GO111MODULE=on refuses GOPATH mode, which
# ignores go.mod/go.sum; with GOMODCACHE pinned, GOPATH alone cannot redirect modules.
export GOENV := off
export GO111MODULE := on
unexport GOROOT
unexport GOTMPDIR
VERSION := dev
# -bindnow: full RELRO on the PIE ELF (BIND_NOW + NOW flags, verified by
# scripts/makefile_pins_test.py); partial RELRO leaves the GOT lazy-bound.
LDFLAGS := -s -w -bindnow -X main.version=$(VERSION)
# Preflight before any `go` shell-out: without Go, those $(shell ...) calls
# would fail with a bare `go: not found` and then a misleading `cannot parse
# go version`. `help` (explicit, or bare `make` via .DEFAULT_GOAL) is the
# only goal allowed to run go-less; every other goal errors here naming the
# pin, read straight from go.mod (GO_VERSION is not derived yet).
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
# tailcat's official build-tags.txt (ReleaseTags in its internal/buildtags,
# for the tailcat version pinned in go.mod) omits every tailscale.com
# feature the library does not need (dns, serve, webclient, aws, cloud,
# ...): ~16% smaller binary, less linked attack surface. makefile-pins fails
# if this list drifts from the pinned tailcat's build-tags.txt. Via GOFLAGS
# so every go invocation here (build/vet/test/list, all GOOS) sees the same
# tags; plain `go test` outside make builds without them (larger, same
# behavior).
TAILCAT_TAGS := ts_omit_ace,ts_omit_acme,ts_omit_advertiseexitnode,ts_omit_advertiseroutes,ts_omit_appconnectors,ts_omit_aws,ts_omit_bird,ts_omit_cachenetmap,ts_omit_captiveportal,ts_omit_capture,ts_omit_cliconndiag,ts_omit_clientmetrics,ts_omit_clientupdate,ts_omit_cloud,ts_omit_colorable,ts_omit_completion,ts_omit_completion_scripts,ts_omit_conn25,ts_omit_connreject,ts_omit_debug,ts_omit_debugeventbus,ts_omit_debugportmapper,ts_omit_desktop_sessions,ts_omit_dns,ts_omit_dnsresolvecache,ts_omit_doctor,ts_omit_drive,ts_omit_exitnodehealth,ts_omit_favorites,ts_omit_flashappliance,ts_omit_health,ts_omit_hujsonconf,ts_omit_identityfederation,ts_omit_ipnbus,ts_omit_iptables,ts_omit_kube,ts_omit_linkspeed,ts_omit_linuxdnsfight,ts_omit_listenrawdisco,ts_omit_logtail,ts_omit_netlog,ts_omit_networkmanager,ts_omit_oauthkey,ts_omit_osrouter,ts_omit_outboundproxy,ts_omit_peerapiclient,ts_omit_peerapiserver,ts_omit_portlist,ts_omit_portmapper,ts_omit_posture,ts_omit_relayserver,ts_omit_remoteconfig,ts_omit_resolved,ts_omit_routecheck,ts_omit_runtimemetrics,ts_omit_sdnotify,ts_omit_serve,ts_omit_serviceclientprefs,ts_omit_synology,ts_omit_syslog,ts_omit_syspolicy,ts_omit_systray,ts_omit_taildrop,ts_omit_tailnetlock,ts_omit_tap,ts_omit_tpm,ts_omit_tundevstats,ts_omit_unixsocketidentity,ts_omit_useexitnode,ts_omit_usermetrics,ts_omit_useroutes,ts_omit_wakeonlan,ts_omit_webbrowser,ts_omit_webclient
export GOFLAGS := -mod=readonly -tags=$(TAILCAT_TAGS)
# Pin module fetching to the public proxy and checksum DB: an ambient GOPROXY/
# GOSUMDB/GOPRIVATE/GONOPROXY/GONOSUMDB could redirect fetches to a mirror or
# direct VCS, or skip sum-DB verification, so two machines would build
# different sources from one go.sum. Empty GOPRIVATE/GONOPROXY/GONOSUMDB leave
# no bypass. No `direct` fallback: a proxy miss fails (-mod=readonly refuses
# the build) instead of fetching mutable content from the origin host.
export GOPROXY := https://proxy.golang.org
export GOSUMDB := sum.golang.org
# GOMODCACHE is pinned to the toolchain default ($GOPATH/pkg/mod, what `go env`
# reports with it blank and GOENV=off), read before it is exported. An ambient
# GOMODCACHE (a pre-seeded cache) is trusted without a go.sum re-hash, so
# tampered source in it would compile silently; GOPROXY/GOSUMDB only govern
# fresh downloads. A deliberate cache stays available as
# `make build GOMODCACHE=/path` (command line beats `:=`), never via environment.
# Parse-time `$(shell)` probes see the ambient environment (exports apply only
# to recipes), so each probe blanks the pinned empties itself: values go
# validates at startup (GOEXPERIMENT/GOARM64=banana, GOFIPS140=only) would fail
# it with a misleading "cannot derive". This probe also clears GOROOT (an
# ambient /bogus would fail it) and GOWORK (a workspace could re-pin the cache),
# and sets the recipes' GOTOOLCHAIN pin (=local would refuse an older local go
# the pin would download).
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
# Host GOOS/GOARCH for build/test/check, from `go env` with both blanked (blank means
# host), so the toolchain's spelling wins over `uname`'s. `cross`/`release` override per
# target. 2>/dev/null: the go-less help goal must not leak `go: not found`.
HOST_OS := $(shell GOAMD64= GOARM64= GODEBUG= GOEXPERIMENT= GOFIPS140= GOOS= GOARCH= go env GOHOSTOS 2>/dev/null)
HOST_ARCH := $(shell GOAMD64= GOARM64= GODEBUG= GOEXPERIMENT= GOFIPS140= GOOS= GOARCH= go env GOHOSTARCH 2>/dev/null)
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
# SOURCE_DATE_EPOCH (reproducible-builds.org): a supplied value is kept verbatim, an
# empty one becomes 0, so a future -buildvcs=true build (Go stamps buildvcs data from
# it) stays reproducible. With -buildvcs=false the binary does not embed it today.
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
LOCAL_GO := $(shell GOAMD64= GOARM64= GODEBUG= GOEXPERIMENT= GOFIPS140= GOTOOLCHAIN=local go version 2>/dev/null | sed -n 's/.*go\([0-9.]*\).*/\1/p')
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
# Test tempdirs live outside the tree: inside it, git discovery from a tempdir finds this
# repo instead of "outside a repo" (and a dirty tree fails repo checks). Root is TMPDIR, TEMP
# or TMP, else /tmp (POSIX only; Windows sets TEMP/TMP and has no /tmp). Its trailing slash (macOS
# TMPDIR) is dropped: a // in every test path breaks tests that compare paths with $HOME.
TEST_TMP := $(patsubst %/,%,$(if $(TMPDIR),$(TMPDIR),$(if $(TEMP),$(TEMP),$(if $(TMP),$(TMP),/tmp))))/sortie-test-tmp
# go build -o sink for `cross`: /dev/null does not exist on Windows cmd/PowerShell hosts.
ifeq ($(OS),Windows_NT)
NULL_BIN := NUL
else
NULL_BIN := /dev/null
endif
# The developer's own git config stays out of the tests: with commit.gpgSign or an init.templateDir hook
# their commits fail. git before 2.32 ignores the variable. curl, git's too, asks http_proxy for the tests'
# own servers unless no_proxy names them.
TEST_ENV := TMPDIR=$(TEST_TMP) GIT_CONFIG_GLOBAL=/dev/null no_proxy=127.0.0.1,localhost,::1
PKG ?=
# Empty by default: `make test-one` without PKG fails with guidance instead of
# running the whole suite (that is `make test`).
RUN ?=

.PHONY: build check check-docs cross fmt help race test test-one release vuln

# Bare `make` lists the targets instead of building, so a fresh clone
# discovers them; as the only go-less goal it works before Go is installed.
.DEFAULT_GOAL := help

help:
	@echo "make build      build binary to .scratch/sortie"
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

fmt:
	gofmt -s -w cmd internal

# test runs go test -v into $(SCRATCH)/test-output.txt (a CI artifact), prints it, the
# slowest tests and any skips, and exits with go test's status. -v gives per-test times.
# -count=1 disables the cache, whose "(cached)" output has no per-test lines and would make
# the summaries describe an older run. Greps are unanchored: subtest lines are indented.
# Timing uses `python3 time.monotonic()` integer seconds (`date +%s` deltas break on a
# clock step); a missing python3 fails the target up front, since an empty start time
# would print a bogus elapsed and still exit 0. CI job/step times are the record across
# runs. `[no test files]` packages are listed apart from `--- SKIP` lines so they never
# count as skips.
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

# race runs the suite under the race detector (needs CGO; the shipped binary
# stays CGO_ENABLED=0). Not in `check` (~3x cost): the nightly race job in
# ci.yml and `make release` run it. Run it locally after changing concurrent
# code. Findings are failures, never suppressed. Otherwise like `test`:
# -count=1, -v into $(SCRATCH)/race-output.txt (a CI artifact), elapsed time,
# slowest tests (with the same no-times note) and skips.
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

# vuln scans the compiled module set for reachable known vulnerabilities.
# govulncheck is a direct require (internal/tools), so go.sum verifies it
# (never @latest). It needs the network (vuln DB), so like `race` it is
# nightly CI + manual, not in the hermetic `check`. GOFLAGS keeps the
# ts_omit_* tags so the scan covers exactly the shipped set, not code the
# binary omits (e.g. dns/serve).
vuln:
	GOFLAGS="-mod=readonly -tags=$(TAILCAT_TAGS)" go run golang.org/x/vuln/cmd/govulncheck ./...

# check runs cheap lint (gofmt, vet, shellcheck, ...) first so failures stop in seconds.
# Nightly CI and release gate race separately (~14s here vs ~6s plain; see `race`).
# gofmt -s covers only cmd/ and internal/: `gofmt -s -l .` picks up generated files
# elsewhere and could fail a second `make check` on a clean tree. TEST_TMP keeps
# test TMPDIR outside the tree.
# Plain `go vet ./...` here and per GOOS in ci.yml cross: naming an analyzer
# (e.g. -composites) disables unnamed defaults, including printf, stringintconv
# and copylocks. composites (unkeyed cross-package literals) and unusedresult are defaults.
# `go fix -diff` fails on suggested rewrites (errorsastype, stringsseq, slicescontains,
# minmax, rangeint, ...); apply them with `go fix ./...` under the Makefile GOFLAGS/tags.
# Conflicting fixes on one node (e.g. stringsseq vs slicescontains on a Split loop) fail
# with "fixes skipped" on stderr and no diff; rewrite the loop by hand in one form.
# `go mod tidy -diff` catches stale requirements or missing sums in go.mod/go.sum
# after weekly dependabot bumps, even when readonly builds pass.
# PYTHONWARNINGS=error fails on ResourceWarning, SyntaxWarning, DeprecationWarning, etc.
# shellcheck runs at -S style (strictest; default is warning) plus the optional checks the
# tree passes: masked-return and set-e-suppression catch real defects, the rest is
# hygiene. One flag list covers every shell file (internal/remote/*.sh, scripts/*.sh).
# check-unassigned-uppercase and require-double-brackets run in a second pass over
# scripts/*.sh only: run.sh/setup.sh (bash) read vars from the sourced vars file and use
# [ throughout. require-double-brackets does not fire in #!/bin/sh, so it gates a future
# bash-style edit.
# require-variable-braces stays off (fails on this tree: mass style rewrite).
# add-default-case: every case has an explicit *) arm (empty for fall-through), so a new
# case without one fails. --norc keeps a stray .shellcheckrc (local or $HOME) from
# disabling checks; the flags here are the whole configuration.
# workflow-shell applies the same shellcheck to workflow run blocks
# (scripts/check_workflow_shell.py, which fails loudly on an unrecognized run form).
# py-compile covers scripts/*.py and the embedded Python profiles (internal/remote/*.py),
# so a syntax break in a script the gate never runs (make-sbom.py runs only at release)
# fails before the tag push. Its __pycache__ is gitignored.
# Each step runs in a subshell whose exit status is the step's, so the timing echo
# cannot mask a failure.
# Steps run in batches (gofmt, then the lint/tool batch in parallel, then the tests,
# then the python batch in parallel). Each step's output is buffered to its own file
# and printed in fixed order with its monotonic elapsed time (and (FAILED)); any
# failure stops the gate before the next batch. Batch members share no output path
# and write nothing the others read (read-only diff/lint modes). A step killed before
# it writes its result file counts as failed, never as the previous step's status.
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

# Match ci.yml cross: vet, fix-diff and build all release targets plus windows/amd64.
# Never run foreign binaries; `check` vets only the host GOOS. Parallel targets
# have separate scratch binaries and report elapsed time. Failures, including
# targets killed before recording a result, dump their buffered logs. Release
# LDFLAGS expose -ldflags or stripped-symbol errors before tagging; VERSION stays dev.
cross:
	@command -v python3 >/dev/null || { echo "make cross: python3 not found on PATH; the per-target timing summary runs python3 (see CONTRIBUTING.md Prerequisites), install it and re-run" >&2; exit 1; }
	@mkdir -p $(SCRATCH); gd=$(SCRATCH)/.cross.$$$$; mkdir -p "$$gd"; trap 'rm -rf "$$gd"' EXIT; \
	pids=""; \
	for p in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do \
	  n=$$(printf '%s' "$$p" | tr '/' '_'); \
	  ( _s=$$(python3 -c 'import time; print(int(time.monotonic()))'); \
	    CGO_ENABLED=0 GOOS=$${p%/*} GOARCH=$${p#*/} go vet ./... >"$$gd/$$n.out" 2>&1 && \
	    CGO_ENABLED=0 GOOS=$${p%/*} GOARCH=$${p#*/} go fix -diff ./... >>"$$gd/$$n.out" 2>&1 && \
	    CGO_ENABLED=0 GOOS=$${p%/*} GOARCH=$${p#*/} go build -trimpath -buildvcs=false -buildmode=pie -ldflags '$(LDFLAGS)' -o "$$gd/bin.$$n" ./cmd/sortie >>"$$gd/$$n.out" 2>&1; \
	    _e=$$?; echo "$$(( $$(python3 -c 'import time; print(int(time.monotonic()))') - _s )) $$_e" >"$$gd/$$n.res" ) & \
	  pids="$$pids $$n:$$!"; \
	done; \
	failed=0; \
	for spec in $$pids; do _n=$${spec%%:*}; _p=$${spec##*:}; wait $$_p; _d=0; _e=1; read _d _e <"$$gd/$$_n.res" || :; if [ $$_e -ne 0 ]; then cat "$$gd/$$_n.out"; echo "cross $$_n: $${_d}s (FAILED)"; failed=1; else echo "cross $$_n: $${_d}s"; fi; done; \
	[ $$failed -eq 0 ]

# dist/: one binary per platform plus checksums.txt, named as update expects.
# checksums.txt is "<hex>  <name>" lines (`update` parses by name) from sha256sum, or
# shasum -a 256 on stock macOS/BSD, which lacks GNU coreutils.
# Pipe the checksum glob through LC_ALL=C sort for locale-independent order
# even when a command-line LC_ALL reaches the recipe shell.
# make-sbom.py writes the SBOM and THIRD-PARTY-LICENSES.txt.
# release runs `race` itself, since `check` does not. The dist builds run
# concurrently as `cross` does (separate output paths and object files, so
# nothing is shared); a target's log is dumped only when it fails, and one
# killed before it writes its status counts as failed.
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
