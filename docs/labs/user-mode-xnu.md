# User-Mode XNU feasibility, syscall dispatch PoC, and Darling on Grok VMs

Grok's Firecracker VMs (`6.12.120+`, x86_64) block loadable kernel modules (`nomodule` latches `/proc/sys/kernel/modules_disabled=1`; see [VM benchmarks](vm-benchmarks.md#grok-linux-vm-capabilities)) and lack nested KVM (`/dev/kvm` absent). This note evaluates running XNU/Darwin workloads purely in Linux userspace on those VMs:

1. Mapping `AFK-surf/xnulinux`'s Foreign Kernel Interface (`fki.h` v6, including PR #226 `x86_64` support) to Linux 6.12 userspace primitives.
2. Live verification of `PR_SET_SYSCALL_USER_DISPATCH`, `userfaultfd(2)`, and `memfd_create(2)` on a Grok Firecracker VM.
3. Live test of Darling (`dserver`, pure userspace Mach-O/Darwin) on a Grok Firecracker VM.

## 1. User-Mode XNU design (`fki.h` v6 -> Linux 6.12 userspace)

`AFK-surf/xnulinux` separates Linux host integration into `fki-ko/fki.h` (v6), a hypervisor-shaped C ABI with no Linux structs crossing the boundary. Crucially, `fki.h` already defines **`FKI_CAP_EL0`** ("hosted kernel runs at EL0") and **`fki_as_*` / `fki_utcb_*`** (`FKI_STOP_SYSCALL`, `FKI_STOP_PAGEFAULT`, `FKI_STOP_EXCEPTION`, `FKI_STOP_INTERRUPT`). PR #226 (`feat(x86_64): run XNU and macOS on x86_64 Linux, Intel and AMD`, +14,285/-81 across 94 files) adds `fki_x86_64.c` / `fki_x86_user.S` and XNU's `LINUX64` x86_64 machine layer (booting PureDarwin to `zsh` with no Apple binaries).

To run `xnu` as a Linux userspace process (no `fki.ko`/`xnu.ko`, no KVM), a userspace FKI host (`libfki-user`) would implement `fki.h` as follows:

| `fki.h` surface | Kernel `fki.ko` | Userspace Linux 6.12 equivalent (`FKI_CAP_EL0`) |
| --- | --- | --- |
| `fki_kmem_alloc` / `fki_kmem_alias` / `fki_contig_alloc` | Kernel vmalloc/CMA + high-window PTEs (`FKI_CAP_HIGH_WINDOW`) | `memfd_create(2)` + `mmap(MAP_SHARED \| MAP_FIXED_NOREPLACE)` at fixed synthetic PA offsets; `fki_kmem_alias` maps same `memfd` at second VA |
| `fki_high_map` / `unmap` / `flush` | Direct PTE edits + TLB shootdown | `mmap` / `munmap` / `mprotect` on the backing `memfd` |
| `fki_as_create` / `destroy` / `map` / `unmap` | Per-process hardware page tables | One Linux child process (or `userfaultfd`-backed address space) per Darwin task; `UFFDIO_COPY`/`UFFDIO_ZEROPAGE`/`madvise(MADV_DONTNEED)` for demand-paged `pmap` |
| `fki_utcb_run` / `resume` / `FKI_STOP_SYSCALL` | Ring-0/EL1 `world.S` switch + syscall trap | `PR_SET_SYSCALL_USER_DISPATCH` (`SIGSYS` + `ucontext_t`, Darwin x86_64 `0x2000000` BSD / `0x1000000` Mach classes, Carry Flag in `REG_EFL`) or `seccomp_unotify` / `ptrace(PTRACE_SYSEMU)` |
| `fki_utcb_run` / `FKI_STOP_PAGEFAULT` / `EXCEPTION` | Hardware fault vector | `userfaultfd(2)` pager thread (`UFFD_EVENT_PAGEFAULT`) + `SIGSEGV`/`SIGILL`/`SIGTRAP` (`SA_SIGINFO`) |
| `fki_enter` / `fki_leave` / `fki_idle_until` / `fki_kick_cpu` | Pinned kthreads with IRQs disabled | Pinned `pthread`s per vCPU; `futex`/`eventfd` + `timerfd` for `fki_idle_until` / `fki_kick_cpu` |
| `fki_counter` / `fki_random` / `fki_log` | Hardware counter, kernel RNG, `printk` | `clock_gettime(CLOCK_MONOTONIC)` / `rdtsc`, `getrandom(2)`, `write(2)` |
| `fki_chan_*` (`/dev/xnu-chan0..2`) & `fki_shm_*` (`/dev/xnu-shm`) | Char devices + shared kernel pages | Unix domain sockets / pipes + `memfd` (`SCM_RIGHTS`) |

**Reusable pieces from `AFK-surf/xnulinux` PR #199 (`maci0:q6a-soft-pac`):**
- **Header-only PAC rewrite/emulation (`fki-ko/pac_{decode,execute,impdef,rewrite}.h`, `scripts/pac-keep.py`, `tests/xnu-patches/isa_emulate.c`):** Can run directly in a userspace `FKI_CAP_EL0` host (`SIGILL` / `userfaultfd` page-in rewrite) to run `arm64e` code on ARM64 Linux hosts without `FEAT_PAuth` (no pointer-forgery protection).
- **Userspace GPU/CPU-Metal stack (`gpu/xnu-drm/xnudrmd_virgl.c`, `gpu/venus/`, `gpu/xnu-cpu-metal/`):** `xnudrmd` + single-process threaded `virglrenderer` Venus (and Lavapipe `xnu-cpu-metal` for headless/GPU-less VMs like Grok) already runs in userspace; with `memfd`-backed guest RAM, zero-copy buffer sharing avoids `fki_hostcall.c`'s kernel `dma-buf` export.
- **FKI test suites (`fki-ko/test/{common,softpac,dmabuf}/`):** Reusable conformance tests for a `libfki-user` implementation.

**Remaining non-trivial gaps (not solved by `libfki-user` alone):**
- **Build & link:** XNU's `xnu-ko` links as a kernel Mach-O/ELF object expecting kernel-high VAs; userspace requires relocatable PIE/low-VA linking (`< 0x00007fff...`) and removing any remaining privileged instructions (`cli`/`sti`/`swapgs`/`mov cr3`).
- **Per-task isolation:** `PR_SET_SYSCALL_USER_DISPATCH` shares one process address space unless each Darwin task runs in its own Linux process (`clone` without `CLONE_VM`) coordinated over shared `memfd` + IPC, adding context-switch overhead vs `fki.ko`.
- **No eBPF shortcut:** eBPF cannot replace `fki_utcb_run`, `pmap`, or syscall redirection (see [VM benchmarks](vm-benchmarks.md#grok-linux-vm-capabilities)).

## 2. Live syscall-dispatch & `userfaultfd` PoC (Grok VM `6.12.120+`)

Tested 2027-01-02 on a disposable Grok Firecracker VM (`umxnu-exp` / `20270102-064314`, Ubuntu 24.04.5 LTS, kernel `6.12.120+`, removed after test):

- **`PR_SET_SYSCALL_USER_DISPATCH` (unpriv + root):** Works. Trapped raw `syscall` instructions carrying Darwin x86_64 numbers (`0x2000014` BSD `SYS_getpid`, `0x2000004` BSD `SYS_write`, `0x100001c` Mach `mach_reply_port`) in a `SIGSYS` handler, dispatched to Linux syscalls, set `REG_RAX` + Darwin Carry Flag (`REG_EFL`), and kept selector `ALLOW` across `rt_sigreturn`.
  - **50,000-call microbenchmark (`0x2000014`):** `1,569 ns/call` unprivileged (`uid=1000`), `1,406 ns/call` root (`uid=0`).
- **`userfaultfd(2)`:** `CONFIG_USERFAULTFD=y`, `vm.unprivileged_userfaultfd=0`. Unprivileged returns `EPERM`; root (`sudo -n`) succeeds (`features=0x1ffff`) and demand-paged a 4 KiB page via `UFFDIO_COPY` from a background pager thread.
- **`memfd_create(2)`:** Works unprivileged and as root.

## 3. Darling (`darlingserver`) live test (Grok VM `6.12.120+`)

Tested 2027-01-02 on a disposable Grok Firecracker VM (`darling-exp` / `20270102-064645`, Ubuntu 24.04.5 LTS, kernel `6.12.120+`, removed after test). Installed `darlinghq/darling` `v0.1.20260608` (`debs_20260608.zip`, `0.1.20260609~noble_amd64.deb`, all 21 `.deb`s via `apt-get install -y ./darling*.deb`; requires no kernel module and no `/dev/kvm`):

- `darling shell uname -a` -> `Darwin cursor 20.6.0 Darwin Kernel Version 20.6.0 x86_64`
- `darling shell sw_vers` -> `ProductName: macOS`, `ProductVersion: 11.7.4`, `BuildVersion: Darling`
- `darling shell /bin/echo "hello from Darwin Mach-O on Grok Firecracker VM"` -> succeeded (`file /usr/libexec/darling/bin/echo`: `Mach-O 64-bit x86_64 executable, flags:<NOUNDEFS|DYLDLINK|TWOLEVEL|PIE>`)
- Backend process: pure-userspace `darlingserver /home/ubuntu/.darling 1000 1000 4 1` (plus `libfuse2t64` / `/dev/fuse` for prefix mounting).
- **Takeaway:** x86_64 Mach-O CLI binaries run out of the box on Grok Firecracker VMs today via Darling (`darlingserver`), whereas booting the real XNU kernel requires either a userspace `libfki-user` (`FKI_CAP_EL0`) port or a host that allows kernel modules / HVF (see [Tart macOS provider](../backend/tart.md)).
