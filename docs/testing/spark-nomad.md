# Nomad GPU scheduling on spark1

Verified over SSH 2026-12-12 (Linux arm64, NVIDIA GB10, driver 580.196.07, Nomad 2.1.1): temp unprivileged loopback Nomad server/client + RO `raw_exec` `/usr/bin/nvidia-smi` query (no GPU compute/mem alloc; existing vLLM container untouched).

## Stock NVIDIA plugin

- [1.0.0](https://releases.hashicorp.com/nomad-device-nvidia/1.0.0/) (published Linux arm64, checksum-verified): loaded; `DeviceInfoByIndex()` -> `nvml: Not Supported`.
- [1.1.0](https://releases.hashicorp.com/nomad-device-nvidia/1.1.0/) (amd64-only; built arm64 from [v1.1.0 source](https://github.com/hashicorp/nomad-device-nvidia/tree/v1.1.0), unsigned commit `e0db224e1a77c40fc48a402b2ce275ed8cb88ebf`, `git fsck --strict` clean): loaded; fingerprinting failed (NVML device mem info unsupported). Both left Nomad reporting `missing devices`.

Nomad ZIP matched Sortie's pinned SHA-256; built plugin SHA-256 matched post-SSH transfer.

## Placement by detected metadata

Separate cluster published RO host-queried `meta.gpu_name` + `meta.gpu_uuid`; matching both exited 0 w/ same GB10 UUID (0 devices requested/assigned).

## Experimental device assignment

Apply [gb10.patch](../../scripts/e2e-nomad/gb10.patch) to 1.1.0, cross-compile arm64:

```sh
test "$(git rev-parse HEAD)" = e0db224e1a77c40fc48a402b2ce275ed8cb88ebf || exit 1
git apply --index --unidiff-zero /absolute/path/to/sortie/scripts/e2e-nomad/gb10.patch
GOOS=linux GOARCH=arm64 CGO_ENABLED=1 CC=aarch64-linux-gnu-gcc \
  go build -mod=readonly -trimpath -o /absolute/path/to/temp/plugins/nomad-device-nvidia ./cmd
```

Patch leaves device mem, BAR1 mem, mem clock fingerprint fields nil only on NVML `ERROR_NOT_SUPPORTED` (omitted by Nomad); preserves other error handling, identity, health.

Advertised real GB10 UUID as healthy (upstream default); batch job requesting 1 `nvidia/gpu` exited 0 w/ matching assigned/fingerprinted/task UUID. `raw_exec` uses host device access (does not prove isolation/exclusivity vs vLLM).

### Experimental device statistics

Keeps successful NVML readings (incl. true zeros), omits optional metrics on `ERROR_NOT_SUPPORTED` (incl. mem summary if framebuffer usage/cap unavailable), propagates other errors, converts mW→whole W (no max-power denominator).

[Nomad client stats API](https://developer.hashicorp.com/nomad/api-docs/client#read-stats) `DeviceStats` @ 08:48:04 UTC (device key matching fingerprint/assignment):

|API metric|Value|
|-|-:|
|Temperature|48 °C|
|Power usage|13 W|
|GPU utilization|0%|
|Memory utilization (bandwidth)|0%|
|Encoder utilization|0%|
|Decoder utilization|0%|

Absent: framebuffer mem, BAR1 buffer, 3 ECC counters. Scheduled query exited 0 (48 °C, 13.26 W, 0% GPU util); patched upstream `go test -mod=readonly ./...` passed. All agents/temp artifacts cleaned; no persistent host changes.
