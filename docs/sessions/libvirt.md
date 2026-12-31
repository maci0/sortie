# Open sessions in virt-manager

```sh
sortie libvirt --ui
```

Prints URI, serves until Ctrl-C. `--ui`: launches `virt-manager` (or attaches to running `sortie libvirt`); else `virt-manager -c 'URI'`, `virsh -c 'URI' list --all`, or File → Add Connection → Custom URI (no trailing space/newline). Linux/macOS; nothing installed remotely.

Saved session = QEMU/KVM domain named by session name (or ID).

|State|Meaning|
|-|-|
|Running|SSH answers, or provider reports running (incl. unarchived Grok VMs post-turn)|
|Paused|Paused via libvirt (`sortie pause`), unchecked, unreachable SSH, or unreachable Grok VM post-turn (suspended)|
|Shut off|Stopped via libvirt, or provider reports stopped (archived/cancelled/expired)|
|Crashed|Provider reports failure/refusal|

Name/description immediate; rest needs Linux. Graphs poll 1s, details 5s; [last readings](../recovery.md#state-and-durability) persist across restarts (unreachable keeps prior details sans display/graphs).

Startup batches Grok agent states in 1 call pre-dial (≤128 concurrent conns, ≤8/addr). Unreachable: exp backoff 1s–30s (immediate on addr change); provider-stopped: waits until running or 10m. Adds/removals appear ~0.1s while connected. 122 tailcat machines @ 238ms RTT read <4s.

|Machine page|Shows|
|-|-|
|Overview|Name, profile, arch, emulator, firmware; Description: OS/kernel, hostname, boot time, root FS, primary IPs, RunPod GPU/cloud/hourly rate when recorded, backend + SSH addr or non-secret tailcat ID, Tailscale IPs (if any), repo@branch + checkout, session ID/created, image, labels|
|OS information|Local `libosinfo` distro/ver (fallback: base rolling distro e.g. Arch Linux for CachyOS, else Generic Linux; exact OS in Description)|
|Performance|CPU, mem, disk, net graphs|
|CPUs, Memory|CPU count/model, sockets/cores/threads when detected, total RAM|
|Disk|Root FS dev + size|
|NIC|MAC, driver, MTU, link state when known, default IPv4 route iface IPs + `tailscale0` (if any)|

|Edit → Connection Details|Shows|
|-|-|
|Overview|Aggregate CPUs + RAM of read running/paused machines|
|Virtual Networks|1/session (iface + subnets)|
|Storage|1 pool/session (root FS size + usage)|

Networks/pools inactive until read; other fields (chipset, disabled DHCP range) are virt-manager defaults. Enable mem/disk/net graphs: Edit → Preferences → Polling or:

```sh
for graph in memory disk net; do
  gsettings set org.virt-manager.virt-manager.stats enable-$graph-poll true
done
```

## Reading the fleet with virsh

Use the URI printed by `sortie libvirt`. Replace `worker` with the session name or ID.

```sh
virsh -c "$URI" domstats worker --cpu-total --vcpu --balloon --block --interface
virsh -c "$URI" cpu-stats worker
virsh -c "$URI" vcpuinfo worker
virsh -c "$URI" guestinfo worker
virsh -c "$URI" metadata worker urn:sortie:session:1
virsh -c "$URI" nodecpustats
virsh -c "$URI" nodememstats
virsh -c "$URI" freecell --all
```

|View|Source and limits|
|-|-|
|`dumpxml`, `metadata`|Read-only `urn:sortie:session:1` element with ID, backend, profile, creation time and optional provider, cloud, GPU, GPU count and USD/hour. The rate comes from the saved session.|
|`domstate --reason`|Explicit libvirt pause, shutdown or destroy. Provider state alone leaves the reason unknown.|
|`guestinfo`, `domtime`|Linux release, kernel build, hostname, time zone, load averages, root FS and addresses when available. Guest time advances from the last whole-second reading and can lag by transport time.|
|`cpu-stats`, `vcpuinfo`|Guest busy time, including aggregate user and system time. Per-CPU times follow online guest CPU order up to 256 CPUs. Affinity shows the whole synthetic host. Physical placement is unknown.|
|`dommemstat`|Available memory drives virt-manager's usage graph. Includes sample time, cache, swap I/O and page faults when available. Guest usage cannot determine hypervisor RSS.|
|`domblkstat`, `domblkinfo`|Operations, bytes and cumulative I/O time across guest disks. Capacity and allocation describe the root filesystem only.|
|`domifstat`, `domif-getlink`|Separate bytes, packets, errors and drops for the primary interface and `tailscale0`. Traffic through both layers counts on both. Linux may report an unknown tunnel link state.|
|`nodecpumap`, `nodecpustats`, `nodememstats`, `freecell`|One synthetic NUMA node. CPU and RAM inventory includes active sessions with cached hardware. Usage totals include sessions with live readings only. `freecell` reports available RAM. CPU maps and cell topology cover up to 16,384 CPUs.|

`domstats` honors group and state filters. Unsupported groups are omitted unless `--enforce` requests an error. Live counters disappear when readings stop. Containers can expose host-wide Linux counters. The bridge cannot infer physical devices, GPU utilization, hypervisor scheduling, or other mounts from these readings.

## Text console

`sortie ssh` (in checkout for Gauntlet) via pre-opened shell/connected machine. ≥20ms RTT: predicts local echo for chars/backspaces at prompts (corrects mismatches); off for passwords, full-screen apps, colorized input (echo-off apps at normal prompt may echo ≤1s). libvirt omits resize (80×24 default; `stty cols 160 rows 48`).

## VNC

Lowest-port VNC (5900–5999) on `127.0.0.1`/`0.0.0.0`. Grok VMs run passwordless desktop on 5901; else TigerVNC:

```sh
sortie exec worker 'nohup Xvnc :1 -localhost -SecurityTypes None >/dev/null 2>&1 &'
```

Any local user on the remote machine can connect to passwordless VNC. Displays appear in seconds (View → Consoles); windows open pre-connect; connect errors print in `sortie libvirt` terminal (virt-manager shows disconnect only).

Passwordless RFB ≥3.8 (passworded/older pass through) decodes frames locally:
- **Prefetch:** TigerVNC frames pre-click (8 concurrent), kept post-close, polled ~1s (backs off on sustained changes/many machines); live updates after 1 RTT.
- **Quality:** JPEG photos/video, exact text; TigerVNC sharpens idle areas 4–6s on Grok VMs (high quality from start at <30ms RTT).
- **Fences:** 10 Hz while open + 5m post-input to avoid TCP idle slowdown on continuous-update servers.

`sortie screenshot worker desktop.png`: direct lossless PNG (also Windows; passwordless VNC, new file; ~4.7 MB Grok 1920×1200). `virsh -c 'URI' screenshot worker desktop.png`: via libvirt socket.

## Actions

|Action|virt-manager / virsh / virt-xml|Behavior|
|-|-|-|
|Read/monitor|`virsh dominfo`, `domstats`, `dommemstat`, `domblkstat`, `domblkinfo`, `domifstat`, `domifaddr`, `vcpucount`, `domhostname`, `domfsinfo`, `guestinfo`, `domcontrol`, `domjobinfo`, `domtime`, `desc`, `net-dhcp-leases`, `domcapabilities`|Live HW, counters, guest OS/kernel/hostname, root FS, net leases from Sortie readings|
|Start|Run / `virsh start`|Wakes/resumes stopped cloud VM, reruns stopped script (`sortie start`), reconnects monitoring|
|Pause|Pause / `virsh suspend`, `dompmsuspend`|Ends Grok turn + marks `no_hold` (`sortie pause`), disconnects monitoring until resumed; refused non-Grok|
|Resume|Resume / `virsh resume`|Resumes/wakes paused cloud agent (`sortie resume`), reconnects monitoring|
|Wake|`virsh dompmwakeup`|Zero-token Grok `/proc/uptime` wake (no turn), reconnects monitoring|
|Shut Down|Shut Down / `virsh shutdown`|Stops script/gauntlet (`sortie stop`) or pauses Grok shell turn, disconnects monitoring; refused non-Grok shells|
|Force Off|Force Off / `virsh destroy`|Best-effort stop or Grok pause, disconnects monitoring, marks shut off|
|Reboot/Reset|Reboot, Force Reset / `virsh reboot`, `reset`|Restarts script (`sortie restart`); refused shells/Gauntlet|
|Delete|Delete / `virsh undefine`|Removes session + releases VM (`sortie rm`; deletes cloud shells/unreachable scripts; still refuses Gauntlet w/ unpushed work or missing GitHub token for deploy keys)|
|Rename|`virsh domrename`, `edit`, `virt-xml`, XML tab|Renames local session (`sortie rename`)|
|Edit labels|`virsh desc`, `edit`, `virt-xml --edit --metadata description=...`, Overview → Description|Updates `KEY=VALUE` labels via `Labels:` line, bare `KEY=VALUE` list, or empty to clear; refuses RO/HW edits|
|Screenshot|`virsh screenshot`|PNG frame from passwordless VNC|

## Limits

- Refused: `virsh define`/`virt-install`, clone, migrate, snapshots, HW edits (`vcpu`, `memory`, devices).
- Rename shut-off domains: `virsh domrename`, `virsh edit`, or XML tab (Overview → Name calls `undefine` + `defineXML`).
- Conns stay open while attached + 5m linger (prevents cloud VM release); Ctrl-C when done.
- 1 SSH conn/machine: readings (traffic scales with CPU count), waiting shell, buffered frame w/ TigerVNC (9 MB @ 1920×1200). Prefetch cap: `clamp(RAM/64, 384 MiB, 2 GiB)` (~43 frames @ 384 MiB); extra displays fetch on open, keep ≤4/3 cap.
- Linux: ~12 MB fixed WireGuard RX buffers/tailcat tunnel (~1.4 GB for 122 tunnels).
- Socket: `$XDG_RUNTIME_DIR/sortie/libvirt.sock` (else `libvirt/libvirt.sock` in [session store](local-state.md)), user-only perms.

[Sessions](README.md) · [Resource dashboard](stats.md) · [Measured latency](../labs/virt-manager-latency.md) · [Documentation](../README.md)
