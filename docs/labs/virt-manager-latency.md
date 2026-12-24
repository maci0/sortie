# Latency of virt-manager on distant machines

Tested 2026-12-25 with virt-manager 5.1.0 and libvirt 12.10.0 on Linux. [`scripts/e2e/virt_manager.py`](../testing/README.md#virt-manager-latency) clicked through the unmodified virt-manager on a hidden display. Machines were a local sshd and TigerVNC server behind a delay of 238 ms per round trip, as measured to a Grok VM. Runs of 0.36.0 and the changed version alternated on a shared computer with other work running. No cloud VM was used, so the times over a tailcat tunnel are not measured.

## Results

Median (minimum to maximum), in ms:

| | 0.36.0 | Changed |
|---|---|---|
| Slowest libvirt call in the user interface, per run | 485.8 (484.6 to 493.1) | 0.5 (0.3 to 0.7) |
| Text console, until the first output | 2493 (2483 to 2614) | 554 (545 to 580) |
| Window of a machine, until it is built | 162 (84 to 342) | 117 (88 to 320) |
| Window of a machine, until the picture | 669 (577 to 851) | 605 (578 to 824) |
| Freezes over 50 ms, sum per run | 2427 (2284 to 3053) | 1026 (992 to 1377) |

Three machines, 4 runs with 3 windows each. The differences for the window are within the noise.

| 100 machines | 0.36.0 | Changed |
|---|---|---|
| Until all are read | 22770 (22743 to 22834) | 7589 (7558 to 7657) |
| Freezes over 50 ms from the list to the last reading | 0 | 0 |
| Slowest libvirt call in the user interface, per run | 484.6 (484.0 to 486.0) | 1.2 (1.1 to 3.3) |
| Click on NIC | no such page | 20.5 (7.0 to 44.1) |
| Connection Details | 47 (36 to 69) | 91 (75 to 114) |

Three runs with 3 windows each. The last two rows are what 100 networks and pools cost, which 0.36.0 did not show.

## Causes

- **Display.** virt-manager asks for the display in its user interface and waits. The reply now goes out before the connection to the VNC server exists.
- **Console.** It opened its own SSH connection. It now takes over the one of the readings and requests the terminal without waiting for the answer.
- **Readings.** Sortie connected to 8 machines at a time, now to 32.
- **Networks and pools.** virt-manager lists everything again after an event for a network or pool it does not know. When 100 appeared with their first readings, it created 2076 pool objects and froze for 2.4 s in total. They now exist from the start and become active.
- **Events.** virt-manager calls back several times for each event. The events of two machines are now 20 ms apart. Before that, single freezes took up to 134 ms.

## What remains

The remaining freezes contain no wait for Sortie. virt-manager builds a window in one step of 85 to 170 ms, and loads the operating system database of libosinfo for the first one, which takes another 190 to 250 ms. Its start takes about 300 ms before the list appears.

Starting it with `OSINFO_SYSTEM_DIR` set to a directory with 10 distributions instead of 54 vendors cut that load to 120 to 170 ms. The gain is too small for another setup step.

## Not done

- **A VNC connection opened in advance.** Some servers end when a client leaves or accept only one.
- **A spare SSH session for the console.** It would save one round trip and occupy one of the sessions sshd allows per connection.
- **A display error shown by virt-manager.** Its dialog blocks the window, and it then reconnects without end.

[Open sessions in virt-manager](../sessions/libvirt.md) · [Documentation](../README.md)
