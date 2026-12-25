# Nomad GPU scheduling on spark1

Verified over SSH on 2026-12-12 (Linux arm64, NVIDIA GB10, driver 580.196.07, Nomad 2.1.1) using a temp unprivileged loopback Nomad server/client and a read-only `raw_exec` `/usr/bin/nvidia-smi` query (no GPU compute/memory allocation; existing vLLM container untouched).

## Stock NVIDIA plugin

- [1.0.0](https://releases.hashicorp.com/nomad-device-nvidia/1.0.0/) (published Linux arm64, checksum-verified): loaded, but `DeviceInfoByIndex()` returned `nvml: Not Supported`.
- [1.1.0](https://releases.hashicorp.com/nomad-device-nvidia/1.1.0/) (amd64-only release; built arm64 from official [v1.1.0 source](https://github.com/hashicorp/nomad-device-nvidia/tree/v1.1.0), unsigned commit `e0db224e1a77c40fc48a402b2ce275ed8cb88ebf`, `git fsck --strict` clean): loaded, but fingerprinting failed because NVML reported device memory info unsupported. Both stock plugins left Nomad reporting `missing devices`.

Nomad archive matched Sortie's pinned SHA-256; locally built plugin SHA-256 matched after SSH transfer.

## Placement by detected metadata

A separate cluster published read-only host-queried `meta.gpu_name` and `meta.gpu_uuid`; matching both exited 0 with the same GB10 UUID, requesting/assigning 0 devices.

## Experimental device assignment

Apply [gb10.patch](../../scripts/e2e-nomad/gb10.patch) to commit 1.1.0 and cross-compile for arm64:

```sh
test "$(git rev-parse HEAD)" = e0db224e1a77c40fc48a402b2ce275ed8cb88ebf || exit 1
git apply --index --unidiff-zero /absolute/path/to/sortie/scripts/e2e-nomad/gb10.patch
GOOS=linux GOARCH=arm64 CGO_ENABLED=1 CC=aarch64-linux-gnu-gcc \
  go build -mod=readonly -trimpath -o /absolute/path/to/temp/plugins/nomad-device-nvidia ./cmd
```

The patch leaves device memory, BAR1 memory, and memory clock fingerprint fields nil only on NVML `ERROR_NOT_SUPPORTED` (omitted by Nomad), preserving all other error handling, identity, and health reporting.

Patched plugin advertised the real GB10 UUID as healthy (upstream default); a batch job requesting one `nvidia/gpu` exited 0 with matching assigned/fingerprinted/task UUID. Because `raw_exec` uses host device access, this does not prove device isolation or exclusivity vs vLLM.

### Experimental device statistics

Stats keep successful NVML readings (including true zeros), omit optional metrics on `ERROR_NOT_SUPPORTED` (including memory summary if framebuffer usage/capacity is unavailable), propagate other errors, and convert power from mW to whole W without a max-power denominator.

[Nomad client stats API](https://developer.hashicorp.com/nomad/api-docs/client#read-stats) `DeviceStats` at 08:48:04 UTC (device key matching fingerprint/assignment):

| API metric | Value |
| --- | ---: |
| Temperature | 48 °C |
| Power usage | 13 W |
| GPU utilization | 0% |
| Memory utilization (bandwidth) | 0% |
| Encoder utilization | 0% |
| Decoder utilization | 0% |

Framebuffer memory, BAR1 buffer, and three ECC counters were absent. Scheduled query exited 0 (48 °C, 13.26 W, 0% GPU util); patched upstream `go test -mod=readonly ./...` passed. All agents and temporary artifacts were cleaned up with no persistent host changes.
