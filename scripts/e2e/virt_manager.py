#!/usr/bin/env python3
"""Time the real virt-manager against `sortie libvirt` with a simulated distance to the machines.

    scripts/e2e/virt_manager.py [--rtt MS] [--runs N] [--machines N] [--saved] [--shots DIR] SORTIE [SORTIE...]

Runs alternate between the given binaries. Each one starts an sshd and a VNC server for the current user on
127.0.0.1, delays their traffic, and clicks through the windows of the first three machines on a hidden display.
All machines are this one, so they share one stream of readings and one desktop of 1920x1200 pixels.
Each run starts without readings of an earlier one, or with --saved, with those of an uncounted first run.
Everything lives in ~/.cache/sortie-virt-manager and no saved session or setting is touched. The machine
must be idle. Needs sshd, ssh-keygen, Xvnc, Xvfb, dbus-run-session and virt-manager 5.
"""
import argparse
import asyncio
import json
import os
import pathlib
import pwd
import random
import shutil
import socket
import statistics
import subprocess
import sys
import time

WORK = pathlib.Path.home() / ".cache" / "sortie-virt-manager"
OPENED = 3
LIMIT = 400  # seconds for one pass, of which it pauses 90
VNC_DISPLAY, CLIENT_DISPLAY = 91, 97
WIDTH, HEIGHT = 1920, 1200  # of the desktop
APP = "/usr/share/virt-manager"


def free_ports(n):
    held = [socket.create_server(("127.0.0.1", 0)) for _ in range(n)]
    ports = [s.getsockname()[1] for s in held]
    for s in held:
        s.close()
    return ports


# Runs what the client asked for. The readings of all machines, a loop that starts with "arch=", come from SHARED,
# beginning with the last one that has all details. So does the single reading of ce4dad9, which starts with "set -e".
FORCED = """#!/bin/sh
cd "${0%/*}" || exit
case $SSH_ORIGINAL_COMMAND in
"arch="*)
  test -e command || { printf %s "$SSH_ORIGINAL_COMMAND" >"command.$$" && mv "command.$$" command; }
  until test -s readings && grep -q "^[.]$" readings; do sleep 0.01; done
  exec tail -n +"$(awk 'BEGIN{n=1} n{start=NR;n=0} /^all$/{full=start} /^[.]$/{last=full;n=1} END{print last}' readings)" -f readings ;;
"set -e"*)
  if test -z "$(find reading -mmin -0.066 2>/dev/null)"; then
    "$SHELL" -c "$SSH_ORIGINAL_COMMAND" >"reading.$$" && mv "reading.$$" reading
  fi
  exec cat reading ;;
esac
cd && exec "$SHELL" -c "$SSH_ORIGINAL_COMMAND"
"""
SHARED = """rm -f command readings reading
until test -e command; do sleep 0.01; done
exec "$SHELL" -c "$(cat command)" >readings"""


def paint(c, n, w, h):
    """Paint a desktop with a photo and text, which look different for every n."""
    import cairo
    from gi.repository import Gdk, GdkPixbuf, GLib
    rand = random.Random(n)
    photo = GdkPixbuf.Pixbuf.new_from_bytes(GLib.Bytes(rand.randbytes(96 * 60 * 3)), GdkPixbuf.Colorspace.RGB, False, 8, 96, 60, 96 * 3)
    Gdk.cairo_set_source_pixbuf(c, photo.scale_simple(w, h, GdkPixbuf.InterpType.BILINEAR), 0, 0)
    c.paint()
    c.select_font_face("monospace", cairo.FONT_SLANT_NORMAL, cairo.FONT_WEIGHT_NORMAL)
    c.set_font_size(14)
    for left in (w // 8, w * 5 // 8):
        c.set_source_rgb(*(rand.uniform(.35, 1) for _ in range(3)))
        c.rectangle(left, h // 10, w // 3, h // 3)
        c.fill()
        c.set_source_rgb(0, 0, 0)
        for line in range(h // 3 // 18):
            c.move_to(left + 8, h // 10 + 16 + 18 * line)
            c.show_text("".join(rand.choices("abcdefghijklmnop   ", k=w // 3 // 10)))


def desktop():
    """Show a desktop on the whole screen, and another one for every line on stdin."""
    import gi
    gi.require_version("Gdk", "3.0")
    gi.require_version("Gtk", "3.0")
    from gi.repository import GLib, Gtk
    changes, area, window = [0], Gtk.DrawingArea(), Gtk.Window(type=Gtk.WindowType.POPUP)

    def change(*_):
        if not sys.stdin.buffer.raw.read(1):
            Gtk.main_quit()
        changes[0] += 1
        area.queue_draw()
        return True
    area.connect("draw", lambda _, c: paint(c, changes[0], WIDTH, HEIGHT))
    window.add(area)
    window.set_default_size(WIDTH, HEIGHT)
    window.show_all()
    GLib.io_add_watch(0, GLib.IO_IN | GLib.IO_HUP, change)
    Gtk.main()


def prepare(machines):
    """Write the keys, sshd configuration and session records of a fresh lab, and return its ports."""
    shutil.rmtree(WORK, ignore_errors=True)
    for d in ("home/.ssh", "state/sortie", "run"):
        (WORK / d).mkdir(mode=0o700, parents=True)
    WORK.chmod(0o700)
    for key in ("host", "home/.ssh/id_ed25519"):
        subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "", "-f", WORK / key], check=True)
    sshd, *ports = free_ports(1 + machines)
    (WORK / "sshd_config").write_text(
        f"ListenAddress 127.0.0.1\nPort {sshd}\nHostKey {WORK}/host\nPidFile none\nUsePAM no\nStrictModes no\n"
        f"AuthorizedKeysFile {WORK}/home/.ssh/id_ed25519.pub\nPasswordAuthentication no\nAllowTcpForwarding yes\n"
        f"MaxStartups 1000\nForceCommand /bin/sh {WORK}/forced\n")
    (WORK / "forced").write_text(FORCED)
    (WORK / "home/.zshrc").touch()  # without one zsh asks a new user
    host = (WORK / "host.pub").read_text()
    (WORK / "home/.ssh/known_hosts").write_text("".join(f"[127.0.0.1]:{p} {host}" for p in ports))
    for i in range(machines):
        record = dict(name=f"lab{i:03}", id=f"20260101-{i // 60:04}{i % 60:02}", backend="ssh", transport="ssh", addr=f"127.0.0.1:{ports[i]}",
                      user=pwd.getpwuid(os.getuid()).pw_name, branch="", base="", repo="", dir="", workdir="", args=[],
                      profile="shell", created="2026-01-01T00:00:00Z")
        path = WORK / "state/sortie" / f"{record['id']}.json"
        path.write_text(json.dumps(record))
        path.chmod(0o600)
    return sshd, ports


async def delay(rtt_ms, target, ports):
    """Forward ports to target, half of the round trip late in each direction."""
    half = rtt_ms / 2000

    async def pump(reader, writer):
        queue, loop = asyncio.Queue(), asyncio.get_running_loop()

        async def receive():
            while True:
                data = await reader.read(1 << 16)
                await queue.put((loop.time() + half, data))
                if not data:
                    return
        receiver = asyncio.create_task(receive())
        try:
            while True:
                due, data = await queue.get()
                await asyncio.sleep(max(0, due - loop.time()))
                if not data:
                    return
                writer.write(data)
                await writer.drain()
        except ConnectionError:
            pass
        finally:
            receiver.cancel()
            writer.close()

    async def accept(reader, writer):
        await asyncio.sleep(2 * half)  # the TCP handshake
        far_reader, far_writer = await asyncio.open_connection("127.0.0.1", target)
        await asyncio.gather(pump(reader, far_writer), pump(far_reader, writer), return_exceptions=True)

    servers = [await asyncio.start_server(accept, "127.0.0.1", p) for p in ports]
    await asyncio.gather(*(s.serve_forever() for s in servers))


def run_once(binary, args, sshd, ports):
    """Return what one pass of the client measured."""
    if not args.saved:
        (WORK / "state/sortie/libvirt/machines.json").unlink(missing_ok=True)
    env = {k: v for k, v in os.environ.items() if k not in ("WAYLAND_DISPLAY", "SSH_AUTH_SOCK", "SORTIE_SSH_KEY", "DBUS_SESSION_BUS_ADDRESS")}
    env |= dict(HOME=f"{WORK}/home", XDG_STATE_HOME=f"{WORK}/state", XDG_RUNTIME_DIR=f"{WORK}/run", XDG_CACHE_HOME=f"{WORK}/home/.cache",
                XDG_CONFIG_HOME=f"{WORK}/home/.config", XDG_DATA_HOME=f"{WORK}/home/.local/share")
    log = open(WORK / "log", "w")
    started = []

    def start(*args, **kw):
        started.append(subprocess.Popen([str(a) for a in args], stderr=log, **{"stdout": log, **kw}))
        return started[-1]
    try:
        start(shutil.which("sshd") or "/usr/bin/sshd", "-D", "-e", "-f", WORK / "sshd_config")
        start("sh", "-c", SHARED, cwd=WORK)
        start(sys.executable, "-I", __file__, "--delay", args.rtt, sshd, *ports)
        start("Xvnc", f":{VNC_DISPLAY}", "-localhost", "-SecurityTypes", "None", "-geometry", f"{WIDTH}x{HEIGHT}", "-depth", "24",
              "-BlacklistThreshold", 2 * args.machines + 9)  # all machines share this server
        start("Xvfb", f":{CLIENT_DISPLAY}", "-screen", "0", "1600x1000x24")
        time.sleep(1.5)
        changes = start(sys.executable, "-I", __file__, "--desktop", env=env | dict(DISPLAY=f":{VNC_DISPLAY}", GDK_BACKEND="x11"), stdin=subprocess.PIPE)
        time.sleep(1.5)
        server = start(binary, "libvirt", env=env, stdout=subprocess.PIPE, text=True)
        uri = server.stdout.readline().strip()
        out = WORK / "result.json"
        out.unlink(missing_ok=True)
        client = start("dbus-run-session", "--", sys.executable, __file__, "--client", uri, out, args.machines, *([args.shots] if args.shots else []),
                       env=env | dict(DISPLAY=f":{CLIENT_DISPLAY}", GDK_BACKEND="x11", GSETTINGS_BACKEND="memory", NO_AT_BRIDGE="1", CHANGES_FD=str(changes.stdin.fileno())),
                       pass_fds=[changes.stdin.fileno()])
        client.wait(LIMIT + 30)
        if not out.exists():
            sys.exit(f"virt-manager ended without a result, see {log.name}")
        return json.loads(out.read_text())
    finally:
        for p in reversed(started):
            p.terminate()
        for p in started:
            p.wait(20)
        log.close()


def client(uri, out, machines, shots):
    """Run virt-manager in this process, time its libvirt calls and click through its windows."""
    sys.path.insert(0, APP)
    import threading

    import cairo
    import gi
    import libvirt
    gi.require_version("Gdk", "3.0")
    gi.require_version("Gtk", "3.0")
    from gi.repository import Gdk, Gio, GLib, Gtk
    from virtManager import virtmanager

    gui, start = threading.get_ident(), time.monotonic()
    result = dict(gui_calls=[], stalls=[], clicks={}, windows=[], keys=[], changes=[], changing=[], errors=[])
    ms = lambda since: round((time.monotonic() - since) * 1e3, 2)

    def timed(name, call):
        def wrapper(*args, **kw):
            t = time.monotonic()
            try:
                return call(*args, **kw)
            finally:
                if threading.get_ident() == gui:
                    result["gui_calls"].append((name, ms(t)))
        return wrapper
    for cls in (libvirt.virConnect, libvirt.virDomain, libvirt.virNetwork, libvirt.virStoragePool, libvirt.virStorageVol, libvirt.virStream):
        for name, call in list(vars(cls).items()):
            if callable(call) and not name.startswith("_"):
                setattr(cls, name, timed(f"{cls.__name__}.{name}", call))

    beat = [start]

    def heartbeat():
        if ms(beat[0]) > 50:
            result["stalls"].append(ms(beat[0]))
        beat[0] = time.monotonic()
        return True
    GLib.timeout_add(5, heartbeat, priority=GLib.PRIORITY_HIGH)

    def flush():
        for _ in range(3000):
            if not Gtk.events_pending():
                return
            Gtk.main_iteration_do(False)

    def click(name, action):
        t = time.monotonic()
        action()
        flush()
        result["clicks"].setdefault(name, []).append(ms(t))

    def shot(window, name):
        if shots:
            flush()
            w = window.topwin.get_window()
            Gdk.pixbuf_get_from_window(w, 0, 0, w.get_width(), w.get_height()).savev(f"{shots}/{name}.png", "png", [], [])

    def until(done, seconds=30):
        end = time.monotonic() + seconds
        while not done():
            if time.monotonic() > end:
                raise TimeoutError
            yield 5

    points = [4 * (y * WIDTH + x) for y in range(9, HEIGHT, 48) for x in range(9, WIDTH, 48)]
    desktop = dict(changes=-1)

    def change():
        """Change the whole desktop of the machines, except the first time."""
        if desktop["changes"] >= 0:
            os.write(int(os.environ["CHANGES_FD"]), b"\n")
        desktop["changes"] += 1
        surface = cairo.ImageSurface(cairo.FORMAT_RGB24, WIDTH, HEIGHT)
        paint(cairo.Context(surface), desktop["changes"], WIDTH, HEIGHT)
        surface.flush()
        data = surface.get_data()
        desktop["colors"] = [(data[p + 2], data[p + 1], data[p]) for p in points]
    change()

    def current(window):
        """Tell whether the window shows the desktop as it is now, as far as JPEG and fonts allow."""
        pixbuf = window._console.vmwindow_viewer_get_pixbuf()
        if not pixbuf:
            return False
        data, line, size = pixbuf.get_pixels(), pixbuf.get_rowstride(), pixbuf.get_n_channels()
        wrong = 0
        for p, want in zip(points, desktop["colors"]):
            i = p // 4 // WIDTH * line + p // 4 % WIDTH * size
            wrong += any(abs(a - b) > 48 for a, b in zip(data[i:i + 3], want))
            if wrong > len(points) // 12:
                return False
        return True

    def shown(window, start):
        """Wait until the window shows the desktop as it is now, and return how long after start it was drawn."""
        yield from until(window._console._viewer_is_visible)
        display, drawn = window._console._viewer._display, [0, 0]
        handler = display.connect("draw", lambda *_: drawn.__setitem__(1, 1))
        clock = display.get_frame_clock()

        def painted(_):
            if drawn[1]:
                drawn[:] = time.monotonic(), 0
        frame = clock.connect("after-paint", painted)
        display.queue_draw()
        checked = 0
        while True:
            last = drawn[0]
            if last > checked:
                checked = last
                if current(window):
                    break
            if time.monotonic() - start > 60:
                raise TimeoutError
            yield max(1, int((time.monotonic() - start) * 100))  # a check takes 15 ms, which must not add up
        display.disconnect(handler)
        clock.disconnect(frame)
        return round((last - start) * 1e3, 2)

    def script():
        from virtManager.connmanager import vmmConnectionManager
        from virtManager.details import serialcon
        from virtManager.host import vmmHost
        from virtManager.vmwindow import vmmVMWindow
        stats = Gio.Settings.new("org.virt-manager.virt-manager.stats")
        for kind in ("memory", "disk", "net"):
            stats.set_boolean(f"enable-{kind}-poll", True)
        printed, display_data = [], serialcon._DataStream._display_data

        def output(stream, terminal):
            if stream._streamToTerminal:
                printed.append(time.monotonic())
            return display_data(stream, terminal)
        serialcon._DataStream._display_data = output
        conns = lambda: [c for c in vmmConnectionManager.get_instance().conns.values() if c.is_active() and len(c.list_vms()) == machines]
        yield from until(conns)
        conn = conns()[0]
        result["listed"] = ms(start)
        listed = len(result["stalls"])
        vms = sorted(conn.list_vms(), key=lambda v: v.get_name())
        yield from until(lambda: all(v.get_xmlobj().devices.graphics for v in vms), 60)
        result["read"] = ms(start)
        result["reading"] = result["stalls"][listed:]
        yield 1500
        idle = len(result["stalls"])
        yield 6000  # the readings of one period, untouched
        result["idle"] = sum(result["stalls"][idle:])
        for vm in vms[:OPENED]:
            t = time.monotonic()
            window = vmmVMWindow.get_instance(None, vm)
            window.show()
            seen = dict(open=ms(t))
            yield from until(window._console._viewer_is_visible)
            seen["display"] = ms(t)  # connected, but still black
            seen["picture"] = yield from shown(window, t)
            yield 5000
            for _ in range(3):
                freezes, t = len(result["stalls"]), time.monotonic()
                change()
                result["changes"].append((yield from shown(window, t)))
                yield 2000
                result["changing"].append(sum(result["stalls"][freezes:]))
            for again, pause in (("later", 8000), ("soon", 500)):
                window.close()
                if again == "later":
                    change()
                yield pause
                t = time.monotonic()
                window.show()
                seen[again] = yield from shown(window, t)
                yield 2000
            click("details", window.activate_config_page)
            pages = window._details.widget("hw-list")
            for _ in range(5):
                for i, row in enumerate(pages.get_model()):
                    click(str(row[0]).strip(), lambda: pages.get_selection().select_path(Gtk.TreePath.new_from_indices([i])))
                    yield 5
            if shots:
                for i, row in enumerate(pages.get_model()):
                    pages.get_selection().select_path(Gtk.TreePath.new_from_indices([i]))
                    yield 120
                    shot(window, f"{vm.get_name()}-{i}-{str(row[0]).strip().replace(' ', '-').replace(':', '')}")
            click("console", window.activate_console_page)
            printed.clear()
            t, console = time.monotonic(), window._console

            def text_console():
                console._populate_console_menu()
                for item in console._consolemenu._menu.get_children():
                    if getattr(item, "vmm_data", None) is not None and not hasattr(item.vmm_data, "gtype"):
                        item.set_active(False)
                        item.set_active(True)
            click("text console", text_console)
            yield from until(lambda: printed)
            seen["text"] = round((printed[0] - t) * 1e3, 2)
            result["windows"].append(seen)
            yield 1000
            for key in "echo hello":
                printed.clear()
                t = time.monotonic()
                console._serial_consoles[-1]._vteterminal.emit("commit", key, 1)
                yield from until(lambda: printed)
                result["keys"].append(round((printed[0] - t) * 1e3, 2))
                yield 60
            click("close", window.close)
            yield 300
        click("connection details", lambda: vmmHost.show_instance(None, conn))
        host = vmmHost._instances[conn.get_uri()]
        for i, name in enumerate(("overview", "networks", "storage")):
            click(f"connection {name}", lambda: host.widget("details-tabs").set_current_page(i))
            yield 250
            shot(host, f"connection-{name}")
        result["networks"], result["pools"] = len(conn.list_nets()), len(conn.list_pools())

    steps = script()

    def finish():
        with open(out, "w") as f:
            json.dump(result, f)
        os._exit(0)  # from here, since the D-Bus session stays behind when it is ended from outside

    def give_up():
        result["errors"].append(f"not done after {LIMIT} s")
        finish()
    timer = threading.Timer(LIMIT, give_up)
    timer.daemon = True
    timer.start()

    def step():
        try:
            GLib.timeout_add(next(steps), step)
            return False
        except StopIteration:
            pass
        except Exception as e:  # report it with what was measured so far
            result["errors"].append(repr(e))
        finish()
    GLib.timeout_add(200, step)
    sys.argv = ["virt-manager", "--no-fork", "-c", uri]
    virtmanager.runcli()


def report(name, runs):
    def line(what, values):
        if values:
            print(f"  {what:34} n={len(values):<4} median {statistics.median(values):8.1f}  min {min(values):8.1f}  max {max(values):8.1f}")
    print(name)
    line("until all machines are listed (ms)", [r["listed"] for r in runs if "listed" in r])
    line("until all have their details (ms)", [r["read"] for r in runs if "read" in r])
    line("GUI stalls between the two (ms/run)", [sum(r["reading"]) for r in runs if "reading" in r])
    line("worst of them (ms)", [max(r["reading"], default=0) for r in runs if "reading" in r])
    line("stalls in 6 s without a click (ms)", [r["idle"] for r in runs if "idle" in r])
    for key, what in (("open", "open a window"), ("display", "until its display is connected"), ("picture", "until its picture"), ("later", "reopened after a change"), ("soon", "reopened at once"), ("text", "until the console prints")):
        line(what + " (ms)", [w[key] for r in runs for w in r["windows"]])
    line("picture after the window (ms)", [w["picture"] - w["open"] for r in runs for w in r["windows"]])
    line("until a change of the desktop shows", [c for r in runs for c in r["changes"]])
    line("GUI stalls per change (ms)", [c for r in runs for c in r["changing"]])
    line("until a typed key shows (ms)", [k for r in runs for k in r["keys"]])
    line("libvirt calls of the GUI (ms/run)", [sum(ms for _, ms in r["gui_calls"]) for r in runs])
    line("slowest call of the GUI (ms)", [max(ms for _, ms in r["gui_calls"]) for r in runs])
    line("GUI stalls over 50 ms (ms/run)", [sum(r["stalls"]) for r in runs])
    pages = {}
    for r in runs:
        for name, times in r["clicks"].items():
            pages.setdefault(name.split(" :")[0], []).extend(times)
    for name, times in pages.items():
        line(f"click: {name}", times)
    print("  networks and pools shown:", [(r.get("networks"), r.get("pools")) for r in runs])
    for r in runs:
        for e in r["errors"]:
            print("  error:", e)


def main():
    if sys.argv[1:2] == ["--delay"]:
        rtt, target, *ports = sys.argv[2:]
        asyncio.run(delay(float(rtt), int(target), [int(p) for p in ports]))
        return 0
    if sys.argv[1:2] == ["--desktop"]:
        desktop()
        return 0
    if sys.argv[1:2] == ["--client"]:
        client(sys.argv[2], sys.argv[3], int(sys.argv[4]), (sys.argv[5:] or [None])[0])
        return 0
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--rtt", type=float, default=238, metavar="MS", help="round trip to the machines (default 238, as measured to a Grok VM)")
    p.add_argument("--runs", type=int, default=3, metavar="N", help="passes per binary (default 3)")
    p.add_argument("--machines", type=int, default=OPENED, metavar="N", help=f"saved sessions, at least {OPENED} (default)")
    p.add_argument("--saved", action="store_true", help="start with the readings an earlier run saved")
    p.add_argument("--shots", type=pathlib.Path, metavar="DIR", help="save every page as PNG, which disturbs the timing")
    p.add_argument("sortie", nargs="+", type=pathlib.Path)
    args = p.parse_args()
    if args.shots:
        args.shots = args.shots.resolve()
        args.shots.mkdir(parents=True, exist_ok=True)
    sshd, ports = prepare(args.machines)
    runs = {b: [] for b in args.sortie}
    if args.saved:
        run_once(args.sortie[-1].resolve(), args, sshd, ports)
    for _ in range(args.runs):
        for binary in args.sortie:
            runs[binary].append(run_once(binary.resolve(), args, sshd, ports))
    for binary, results in runs.items():
        report(str(binary), results)
    return any(r["errors"] for rs in runs.values() for r in rs)


if __name__ == "__main__":
    sys.exit(main())
