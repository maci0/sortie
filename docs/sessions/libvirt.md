# Open sessions in virt-manager

```sh
sortie libvirt --ui
```

Prints a connection URI and serves until Ctrl-C. Pass `--ui` to launch `virt-manager` connected to it (or attach to an already-running `sortie libvirt`), or connect via `virt-manager -c 'URI'`, `virsh -c 'URI' list --all`, or virt-manager File → Add Connection → Custom URI (no trailing space/newline). Requires Linux or macOS; installs nothing remotely.

Each saved session appears as a QEMU/KVM domain named by session name (or ID).

| virt-manager | Meaning |
|---|---|
| Running | Answers over SSH, or provider reports it running (including unarchived Grok VMs whose agent turn ended) |
| Paused | Paused via libvirt (`sortie pause`), unchecked, unreachable SSH machine, or unreachable Grok VM whose agent turn ended (suspended) |
| Shut off | Stopped via libvirt, or provider reports it stopped (archived, cancelled, or expired) |
| Crashed | Provider reports a failure or refusal |

Name and description appear immediately; other fields require Linux. Graphs poll every 1 s, details every 5 s, and the [last readings](../recovery.md#state-and-durability) persist across restarts. Unreachable machines keep prior details except display and graphs.

Startup batches all Grok agent states in one call before dialing (up to 128 concurrent connections, 8 per address). Unreachable machines retry with exponential backoff (1 s to 30 s) or immediately on address change; provider-stopped machines wait until reported running or 10 min. While connected, session additions/removals appear within ~0.1 s. Under 238 ms simulated RTT, 122 tailcat machines read within 4 s.

| Machine page | Shows |
|---|---|
| Overview | Name, profile, arch, emulator, firmware; description lists OS/kernel, backend + SSH addr or non-secret tailcat ID, Tailscale IPs when present, repo@branch + checkout, session ID/created time, image, and labels |
| OS information | Distro/version from local `libosinfo` (falls back to base rolling distro, e.g. Arch Linux for CachyOS, or Generic Linux; exact OS is in Description) |
| Performance | CPU, memory, disk, and network graphs |
| CPUs, Memory | CPU count/model and total RAM |
| Disk | Root filesystem device and size |
| NIC | MAC, driver model, and IP addresses of the default IPv4 route interface, plus `tailscale0` when present |

| Edit → Connection Details | Shows |
|---|---|
| Overview | Aggregate CPUs and RAM of read running/paused machines |
| Virtual Networks | One network per session with interface and subnets |
| Storage | One pool per session with root filesystem size and usage |

Networks and pools stay inactive until their machine is read; other fields (chipset, disabled DHCP range) are virt-manager defaults.

Enable memory, disk, and network graphs under Edit → Preferences → Polling, or via:

```sh
for graph in memory disk net; do
  gsettings set org.virt-manager.virt-manager.stats enable-$graph-poll true
done
```

## Text console

Runs `sortie ssh` (in checkout for Gauntlet) from a pre-opened shell per connected machine.

At ≥20 ms RTT, Sortie predicts local echo for typed characters and backspaces at prompts (correcting mismatches), disabled for passwords, full-screen apps, and colorized input; echo-off programs at a normal prompt may show input for up to 1 s.

libvirt omits terminal resize, defaulting to 80×24; resize with `stty cols 160 rows 48`.

## VNC

Uses the lowest-port VNC server (5900–5999) on `127.0.0.1` or `0.0.0.0`. Grok VMs run a passwordless desktop on 5901; elsewhere start TigerVNC manually:

```sh
sortie exec worker 'nohup Xvnc :1 -localhost -SecurityTypes None >/dev/null 2>&1 &'
```

Any local user on the machine can connect to a passwordless server. Displays appear within seconds (View → Consoles); windows open before connect, and `sortie libvirt`'s terminal prints connect failures (virt-manager shows only disconnect).

For passwordless servers (RFB ≥3.8; passworded or older servers pass through unchanged), Sortie decodes frames locally to avoid viewer stalls:

- **Prefetch:** fetches TigerVNC frames before click (8 concurrent) and retains them after close, polling every ~1 s (backing off under sustained changes or many machines); live updates follow after 1 RTT.
- **Quality:** JPEG for photos/video, exact text; TigerVNC sharpens idle areas in 4–6 s on Grok VMs (high quality from start at <30 ms RTT).
- **Fences:** sends 10 Hz fences while open and for 5 min after input so continuous-update servers avoid TCP idle slowdown.

`sortie screenshot worker desktop.png` captures a lossless PNG directly (works on Windows too; passwordless VNC, new file; ~4.7 MB for Grok's 1920×1200 desktop); `virsh -c 'URI' screenshot worker desktop.png` captures over the libvirt socket.

## Actions

`virt-manager`, `virsh`, and `virt-xml` can inspect and control sessions directly:

| Action | virt-manager / virsh / virt-xml | Behavior |
|---|---|---|
| Read & monitor | `virsh dominfo`, `domstats`, `dommemstat`, `domblkstat`, `domblkinfo`, `domifstat`, `domifaddr`, `vcpucount`, `domhostname`, `domfsinfo`, `guestinfo`, `domcontrol`, `domjobinfo`, `domtime`, `desc`, `net-dhcp-leases`, `domcapabilities` | Reports live hardware, counters, guest OS/kernel/hostname, root filesystem, and network leases from Sortie's readings |
| Start | Run / `virsh start` | Wakes or resumes a stopped cloud VM, reruns a stopped script workload (`sortie start`), and reconnects monitoring |
| Pause | Pause / `virsh suspend`, `virsh dompmsuspend` | Ends a Grok agent's active turn and marks it `no_hold` (`sortie pause`), disconnecting monitoring until resumed; refused on non-Grok backends |
| Resume | Resume / `virsh resume` | Resumes/wakes a paused cloud agent (`sortie resume`) and reconnects monitoring |
| Wake | `virsh dompmwakeup` | Zero-token Grok `/proc/uptime` wake without starting an agent turn and reconnects monitoring |
| Shut Down | Shut Down / `virsh shutdown` | Stops a script/gauntlet workload (`sortie stop`) or pauses a Grok shell's agent turn, disconnecting monitoring; refused on non-Grok shells |
| Force Off | Force Off / `virsh destroy` | Best-effort workload stop or Grok pause, disconnects monitoring and marks the domain shut off |
| Reboot / Reset | Reboot, Force Reset / `virsh reboot`, `reset` | Restarts a script workload (`sortie restart`); refused on shells and Gauntlet |
| Delete | Delete / `virsh undefine` | Removes the session and releases its VM (`sortie rm`, deleting cloud shells and unreachable script sessions; still refuses Gauntlet sessions with unpushed work or missing GitHub tokens for deploy keys) |
| Rename | `virsh domrename`, `virsh edit`, `virt-xml`, virt-manager XML tab | Renames the local session (`sortie rename`) |
| Edit labels | `virsh desc`, `virsh edit`, `virt-xml --edit --metadata description=...`, virt-manager Overview → Description | Updates session labels (`KEY=VALUE`) via the `Labels:` line, a bare `KEY=VALUE` list, or empty text to clear them; read-only lines and hardware changes are refused |
| Screenshot | `virsh screenshot` | Streams a PNG frame from the machine's passwordless VNC server |

## Limits

- Domain creation (`virsh define` / `virt-install`), cloning, migration, snapshots, and hardware edits (`vcpu`, `memory`, devices) are refused.
- Rename shut-off domains via `virsh domrename`, `virsh edit`, or virt-manager's XML tab (Overview → Name calls `undefine` + `defineXML`).
- Connections stay open while a client is attached plus 5 min linger (keeping cloud agents from releasing unused VMs); stop with Ctrl-C when done.
- One SSH connection per machine carries readings (0.7% CPU core, 130 B/s on Grok), a waiting shell, and (with TigerVNC) a buffered frame (9 MB for 1920×1200). Prefetch memory caps at `clamp(RAM/64, 384 MiB, 2 GiB)` (~43 frames at 384 MiB); extra displays fetch on open and keep up to 4/3 of that cap.
- On Linux, each tailcat tunnel allocates ~12 MB of fixed WireGuard receive buffers (~1.4 GB for 122 tunnels).
- Socket: `$XDG_RUNTIME_DIR/sortie/libvirt.sock` (else `libvirt/libvirt.sock` in [session store](local-state.md)), user-only permissions.

[Sessions](README.md) · [Resource dashboard](stats.md) · [Measured latency](../labs/virt-manager-latency.md) · [Documentation](../README.md)
