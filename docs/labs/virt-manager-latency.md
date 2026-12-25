# Latency of virt-manager on distant machines

Tested 2026-12-25 with virt-manager 5.1.0 and libvirt 12.10.0 on Linux. [`scripts/e2e/virt_manager.py`](../testing/README.md#virt-manager-latency) clicked through the unmodified virt-manager on a hidden display. Machines were a local sshd and TigerVNC server behind a delay of 238 ms per round trip, as measured to a Grok VM. Runs of 0.36.0 and the changed version alternated on a shared computer with other work running. No cloud VM was used. The tunnels below ran through a local relay.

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
- **Readings.** Sortie connected to 8 machines at a time, then to 32 for the tables above, and now to 128.
- **Networks and pools.** virt-manager lists everything again after an event for a network or pool it does not know. When 100 appeared with their first readings, it created 2076 pool objects and froze for 2.4 s in total. They now exist from the start and become active.
- **Events.** virt-manager calls back several times for each event. The events of two machines are now 20 ms apart. Before that, single freezes took up to 134 ms.

## Connecting less and waiting less

These runs compare the changed version above, called first, with the next one, called second. The next one connects to 128 machines at a time, saves the last readings and reads the states of all Grok agents in one call.

In seconds, with a client of the libvirt library, median (minimum to maximum) of alternating runs:

| | First | Second |
|---|---|---|
| 122 machines over tunnels, until all are read (6 starts) | 12.17 (12.15 to 12.21) | 3.63 (3.53 to 3.65) |
| The same, until their details are known at the next start (3 starts) | 12.16 (12.16 to 12.20) | 0.01 (0.01 to 0.01) |
| 50 machines among 70 lost ones, until the 50 are read (1 start) | 23.51 | 3.62 |

With 64 connections at a time, the first row took 6.43 s (3 starts). The CPU time of the server until then was 2.7 to 4.0 s, whatever the number of connections.

virt-manager with 100 SSH machines, median (minimum to maximum) of 3 alternating runs, in ms:

| | First | Second | Second, with saved readings |
|---|---|---|---|
| Until the list appears | 303 (300 to 355) | 353 (353 to 381) | 688 (406 to 716) |
| Until all details are shown | 7520 (7518 to 7552) | 4445 (4424 to 4476) | 688 (406 to 717) |
| Freezes over 50 ms from the list to the last reading | 0 | 0 | 0 |
| Slowest libvirt call in the user interface, per run | 1.5 (1.2 to 4.4) | 0.8 (0.6 to 0.9) | 1.5 (0.6 to 1.6) |

With saved readings, the list appears later because virt-manager loads the details with it. Without them, about 2 s of the time pass because the events of two machines are 20 ms apart, which prevents freezes. Opening a window, its picture and the console take as long as before.

A call for the states of 647 agents took 0.5 s, the first one 1.2 s (5 calls on one Grok account).

Caching the answers to clients would gain nothing. With 100 machines read, the median call took 0.01 to 0.07 ms, and the statistics of all machines 0.67 ms. The server used 1.3% of a CPU core for 100 SSH machines and 4% for 122 tunnels.

122 tunnels took 1.4 GB of memory. In a heap profile of 30, 77% were the receive buffers of wireguard-go, which allocates 128 packets of 64 KiB at a time on Linux and has no setting for it.

## What remains

The remaining freezes contain no wait for Sortie. virt-manager builds a window in one step of 85 to 170 ms, and loads the operating system database of libosinfo for the first one, which takes another 190 to 250 ms. Its start takes about 300 ms before the list appears.

Starting it with `OSINFO_SYSTEM_DIR` set to a directory with 10 distributions instead of 54 vendors cut that load to 120 to 170 ms. The gain is too small for another setup step.

## Not done

- **Answers to clients from a cache.** They take well under 1 ms already, see above.
- **A VNC connection opened in advance.** Some servers end when a client leaves or accept only one.
- **A spare SSH session for the console.** It would save one round trip and occupy one of the sessions sshd allows per connection.
- **A display error shown by virt-manager.** Its dialog blocks the window, and it then reconnects without end.

[Open sessions in virt-manager](../sessions/libvirt.md) · [Documentation](../README.md)
