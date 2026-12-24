# Open sessions in virt-manager

```sh
sortie libvirt
```

The command prints a connection URI and serves it until you press Ctrl-C. Connect from another terminal with `virt-manager -c 'URI'` or `virsh -c 'URI' list --all`, or in virt-manager choose File, Add Connection, Custom URI. libvirt refuses a URI with a space or line break at the end. It needs Linux or macOS and installs nothing on the machines.

Each saved session appears as a virtual machine with its name, or its ID if it has none. The domains report themselves as QEMU/KVM, whatever the machine is.

| virt-manager | Meaning |
|---|---|
| Running | The machine answers over SSH, or its provider reports it running |
| Paused | Unknown: not checked yet, or an SSH machine does not answer |
| Shut off | The provider reports it stopped, or its agent finished |
| Crashed | The provider reports a failure or refusal |

CPU, memory and network graphs need a Linux machine. The host totals are the sums of all machines read so far.

## Text console

The console opens the shell of `sortie ssh`, in the checkout for a Gauntlet session, on its own SSH connection. libvirt does not transmit the window size, so the terminal has 80 columns and 24 rows. Change that in the shell with `stty cols 160 rows 48`.

## VNC

The display is the VNC server with the lowest port from 5900 to 5999 on the machine that listens on 127.0.0.1 or all IPv4 addresses. Grok VMs run one with a desktop on port 5901, without a password. Sortie starts none on other machines. With TigerVNC installed there:

```sh
sortie exec worker 'nohup Xvnc :1 -localhost -SecurityTypes None >/dev/null 2>&1 &'
```

Without a password, every user of the machine can open the display. It appears within a few seconds. If the window is already open, select it under View, Consoles.

Sortie speeds up the display of a server without a password. Photos and video arrive as JPEG and become exact once they rest, while text stays exact. A server with continuous updates, such as TigerVNC, sends changes without waiting for requests. For a round trip under 30 ms, the JPEG quality is higher. A server with a password, or one older than protocol 3.8, is passed through unchanged.

`sortie screenshot worker desktop.png` saves the current frame of the same display without virt-manager. It needs a server without a password, refuses an existing file and also runs on Windows. The frame is compressed without loss: 4.7 MB for the 1920x1200 desktop of a Grok VM with its photo wallpaper.

## Limits

- Starting, stopping, deleting, editing and creating machines is refused. The error names the command to run, such as `sortie rm worker`.
- Sortie connects to the machines only while a client is connected, and keeps one SSH connection to each. An open connection keeps a cloud agent from ending its unused machine. Disconnect or close virt-manager when you are done.
- The socket is `$XDG_RUNTIME_DIR/sortie/libvirt.sock`, or `libvirt/libvirt.sock` in the [session store](local-state.md) without that variable. Only your user can connect.

[Sessions](README.md) · [Resource dashboard](stats.md) · [Documentation](../README.md)
