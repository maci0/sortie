# Open sessions in virt-manager

```sh
sortie libvirt
```

Prints a connection URI and serves until Ctrl-C. Connect via `virt-manager -c 'URI'`, `virsh -c 'URI' list --all`, or virt-manager File → Add Connection → Custom URI (no trailing space/newline). Requires Linux or macOS; installs nothing remotely.

Each saved session appears as a QEMU/KVM domain named by session name (or ID).

| virt-manager | Meaning |
|---|---|
| Running | The machine answers over SSH, or its provider reports it running |
| Paused | Paused via libvirt (`sortie pause`), not checked yet, or an SSH machine does not answer |
| Shut off | Stopped via libvirt, the provider reports it stopped, or its agent finished |
| Crashed | The provider reports a failure or refusal |

Every machine shows its name and description at once. The other values below need Linux on the machine. Sortie reads the graphs' values every second and the rest every 5 seconds. It [saves](../recovery.md#state-and-durability) the last ones, so the next start shows them at once. A machine that stops answering keeps them, except its display and graphs.

One call at the start reads the states of all Grok agents, before Sortie has connected to their machines. Sortie connects to 128 machines at a time and to 8 at one address. It tries a machine that does not answer again after 1 second, then at growing intervals up to 30 seconds, and at once when its address changes. A machine that its provider reports as ended is dialed again when the provider reports it running, or after 10 minutes. While a client is connected, new and removed sessions show within about 0.1 seconds. With a simulated round trip of 238 ms, 122 machines behind tailcat tunnels are read within 4 seconds.

| Page of a machine | Shows |
|---|---|
| Overview | Name, profile and architecture. The description has the system and kernel, the backend with an SSH address, the repository with branch and checkout, the session ID and creation time, and below these the image and labels |
| OS information | The distribution and version. virt-manager names only systems in the libosinfo database of your computer. For others it shows the rolling distribution they are based on, such as Arch Linux for CachyOS, or Generic Linux. The description always has the exact name |
| Performance | CPU, memory, disk and network use |
| CPUs, Memory | Number and model of the CPUs, size of the memory |
| Disk | Device and size of the root filesystem |
| NIC | MAC and IP addresses of the interface with the default IPv4 route. The IP addresses need the `ip` command, which minimal images lack |

| Tab under Edit, Connection Details | Shows |
|---|---|
| Overview | CPUs and memory of all machines read so far that are running or paused |
| Virtual Networks | One network per session with the interface and its subnets |
| Storage | One pool per session with the size and use of the root filesystem |

A network or pool is inactive until its machine was read once. Other values on these pages are virt-manager's defaults, such as the chipset and a disabled DHCP range.

virt-manager draws the memory, disk and network graphs only with their polling switched on under Edit, Preferences, Polling, or with:

```sh
for graph in memory disk net; do
  gsettings set org.virt-manager.virt-manager.stats enable-$graph-poll true
done
```

## Text console

The console is the shell of `sortie ssh`, in the checkout for a Gauntlet session. One waits on every connected machine, so its prompt shows at once.

At a round trip of 20 ms or more, characters and backspaces typed at a prompt show before the machine echoes them. If the machine answers differently, the line is corrected. Sortie does this only where it expects the echo, so not for a password, in full-screen programs or in a shell that colors its input. A program that turns the echo off at a usual prompt shows what you type for up to a second.

libvirt does not transmit the window size, so the terminal has 80 columns and 24 rows. Change that in the shell with `stty cols 160 rows 48`.

## VNC

Uses the lowest-port VNC server (5900–5999) listening on `127.0.0.1` or `0.0.0.0`. Grok VMs run a passwordless desktop on 5901; Sortie starts none elsewhere. With TigerVNC installed:

```sh
sortie exec worker 'nohup Xvnc :1 -localhost -SecurityTypes None >/dev/null 2>&1 &'
```

Without a password, any user on the machine can connect. The display appears within seconds (in an open window: View → Consoles).

The window opens before the display is connected. If that fails, virt-manager says only that the viewer was disconnected, and the terminal of `sortie libvirt` prints the reason.

Sortie speeds up the display of a server without a password. It decodes the picture itself, so virt-manager has little work, also when the whole desktop changes:

- **Before the click.** From TigerVNC, Sortie fetches the picture before you open the window, for 8 machines at a time, and keeps it after you close the window. It asks for changes about every second, and less often while the display keeps changing or with many machines, so what shows first can be some seconds old. The changes follow after one round trip.
- **Quality.** Photos and video arrive as JPEG, while text stays exact. TigerVNC sharpens them once they rest, which took 4 to 6 seconds for the whole desktop of a Grok VM. For a round trip under 30 ms, the JPEG quality is high from the start.
- **Traffic.** A server with continuous updates, such as TigerVNC, sends changes without waiting for requests. While a window is open, and until 5 minutes after the last input, Sortie makes a distant server answer 10 times a second. Without that, the connection slows down when it rests.

A server with a password, or one older than protocol 3.8, is passed through unchanged.

`sortie screenshot worker desktop.png` captures a lossless PNG frame directly (no virt-manager, works on Windows too; requires a passwordless server and a new file; ~4.7 MB for Grok's 1920×1200 wallpaper desktop). `virsh -c 'URI' screenshot worker desktop.png` captures the same PNG over the libvirt socket.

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

- Creating new domains (`virsh define` / `virt-install`), cloning, migrating, snapshots, and changing hardware (`vcpu`, `memory`, devices) are refused.
- To rename a shut-off session, use `virsh domrename`, `virsh edit`, or virt-manager's XML tab rather than Overview → Name (virt-manager's Overview rename calls `undefine` before `defineXML`).
- Sortie connects to the machines when it starts, and stays connected while a client is and for 5 minutes after the last one left, so that a reopened virt-manager is ready at once. An open connection keeps a cloud agent from ending its unused machine. Press Ctrl-C when you are done.
- Each machine has one SSH connection with the readings and a waiting shell, and with TigerVNC a waiting picture. That takes 9 MB of memory for 1920x1200 pixels. Sortie fetches pictures for up to 1/64 of the computer's memory, but at least 384 MiB, which is 43 of them, and at most 2 GiB. A display beyond that is fetched when its window opens, and kept afterwards within another third of that memory. On a Grok VM, the readings take 0.7% of a CPU core and send 130 bytes a second.
- On Linux, each connection through a tailcat tunnel takes about 12 MB of memory, so 122 take 1.4 GB. These are fixed receive buffers of the WireGuard library.
- The socket is `$XDG_RUNTIME_DIR/sortie/libvirt.sock`, or `libvirt/libvirt.sock` in the [session store](local-state.md) without that variable. Only your user can connect.

[Sessions](README.md) · [Resource dashboard](stats.md) · [Measured latency](../labs/virt-manager-latency.md) · [Documentation](../README.md)
