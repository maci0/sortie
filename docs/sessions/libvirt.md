# Open sessions in virt-manager

```sh
sortie libvirt
```

Prints a connection URI and serves until Ctrl-C. Connect via `virt-manager -c 'URI'`, `virsh -c 'URI' list --all`, or virt-manager File → Add Connection → Custom URI (no trailing space/newline). Requires Linux or macOS; installs nothing remotely.

Each saved session appears as a QEMU/KVM domain named by session name (or ID).

| virt-manager | Meaning |
|---|---|
| Running | The machine answers over SSH, or its provider reports it running |
| Paused | Unknown: not checked yet, or an SSH machine does not answer |
| Shut off | The provider reports it stopped, or its agent finished |
| Crashed | The provider reports a failure or refusal |

CPU, memory and network graphs need a Linux machine. The host totals are the sums of all machines read so far.

## Text console

Opens `sortie ssh` (in the checkout for Gauntlet) on its own SSH connection. libvirt does not forward window size (defaults to 80×24; resize in-shell with `stty cols 160 rows 48`).

## VNC

Uses the lowest-port VNC server (5900–5999) listening on `127.0.0.1` or `0.0.0.0`. Grok VMs run a passwordless desktop on 5901; Sortie starts none elsewhere. With TigerVNC installed:

```sh
sortie exec worker 'nohup Xvnc :1 -localhost -SecurityTypes None >/dev/null 2>&1 &'
```

Without a password, any user on the machine can connect. The display appears within seconds (in an open window: View → Consoles).

For passwordless RFB ≥3.8 servers, Sortie accelerates display: photos/video stream as JPEG (higher quality when RTT <30 ms) and refine losslessly at rest while text stays exact; servers supporting continuous updates (e.g. TigerVNC) push changes without waiting for requests. Password-protected or <3.8 servers pass through unchanged.

`sortie screenshot worker desktop.png` captures a lossless PNG frame directly (no virt-manager, works on Windows too; requires a passwordless server and a new file; ~4.7 MB for Grok's 1920×1200 wallpaper desktop).

## Limits

- Start/stop/delete/edit/create are refused with the equivalent Sortie command (e.g. `sortie rm worker`).
- Connects only while a client is attached, keeping one SSH connection per machine (an open connection prevents cloud agents from retiring idle VMs; disconnect or close virt-manager when done).
- Socket: `$XDG_RUNTIME_DIR/sortie/libvirt.sock`, else `libvirt/libvirt.sock` in the [session store](local-state.md); user-only access.

[Sessions](README.md) · [Resource dashboard](stats.md) · [Documentation](../README.md)
