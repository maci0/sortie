# Latency of virt-manager on distant machines

Tested 2026-12-25 with virt-manager 5.1.0 and libvirt 12.10.0 on Linux. [`scripts/e2e/virt_manager.py`](../testing/README.md#virt-manager-latency) clicked through the unmodified virt-manager on a hidden display. Machines were a local sshd and TigerVNC server behind a delay of 238 ms per round trip, as measured to a Grok VM. Runs of the compared versions alternated on a shared computer with other work running. Only [Ready before the click](#ready-before-the-click) and [Pixels instead of messages](#pixels-instead-of-messages) used a Grok VM. The other tunnels ran through a local relay.

## Results

Median (minimum to maximum), in ms:

| | 0.36.0 | Changed |
|---|---|---|
| Slowest libvirt call in the user interface, per run | 485.8 (484.6 to 493.1) | 0.5 (0.3 to 0.7) |
| Text console, until the first output | 2493 (2483 to 2614) | 554 (545 to 580) |
| Window of a machine, until it is built | 162 (84 to 342) | 117 (88 to 320) |
| Window of a machine, until the display is connected | 669 (577 to 851) | 605 (578 to 824) |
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
- **Console.** It opened its own SSH connection. For the tables above it took over the one of the readings and requested the terminal without waiting for the answer. A shell now [waits there](#ready-before-the-click).
- **Readings.** Sortie connected to 8 machines at a time, then to 32 for the tables above, and now to 128.
- **Networks and pools.** virt-manager lists everything again after an event for a network or pool it does not know. When 100 appeared with their first readings, it created 2076 pool objects and froze for 2.4 s in total. They now exist from the start and become active.
- **Events.** virt-manager calls back several times for each event. The events of two machines are now 20 ms apart. Before that, single freezes took up to 134 ms. With 5 ms, the details of 100 machines arrive after 2.6 s instead of 4.1 s, but freezes took up to 347 ms (3 runs), so it stays at 20 ms.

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

With saved readings, the list appears later because virt-manager loads the details with it. Without them, about 2 s of the time pass because the events of two machines are 20 ms apart, which prevents freezes. Opening a window, its display and the console take as long as before.

A call for the states of 647 agents took 0.5 s, the first one 1.2 s (5 calls on one Grok account).

Caching the answers to clients would gain nothing. With 100 machines read, the median call took 0.01 to 0.07 ms, and the statistics of all machines 0.67 ms. The server used 1.3% of a CPU core for 100 SSH machines and 4% for 122 tunnels.

122 tunnels took 1.4 GB of memory. In a heap profile of 30, 77% were the receive buffers of wireguard-go, which allocates 128 packets of 64 KiB at a time on Linux and has no setting for it.

## Ready before the click

A round trip to the machine cannot get shorter. So Sortie now does the work before the click: a shell and the first picture of the display wait on each connected machine, the display of a closed window is kept for the next one, and typed keys show before their echo. These runs compare the second version above with the third, which does this.

virt-manager with one Grok VM, median (minimum to maximum) of 5 alternating runs with 10 keys each, in ms:

| | Second | Third |
|---|---|---|
| Typed key, until it shows | 252 (228 to 361) | 0.4 (0.2 to 27) |
| Text console, until the prompt | 1548 (635 to 2821) | 19 (16 to 26) |
| Picture, after the window is built | 2347 (2195 to 7567) | 125 (106 to 162) |
| Window opened again after 8 s, until the picture | 2985 (2126 to 7448) | 147 (119 to 172) |
| Window opened again after 0.5 s, until the picture | 2824 (1200 to 5575) | 158 (116 to 174) |
| Window, until it is built | 302 (267 to 320) | 251 (239 to 324) |
| Details, after a start without saved readings | 4461 (4140 to 4659) | 3078 (2849 to 3129) |
| Freezes over 50 ms, sum per run | 900 (735 to 1582) | 721 (596 to 853) |

The picture of 1920x1200 pixels has 1 MB, which took 1 to 5 s through the tunnel. Most of the 125 ms is virt-manager decoding it: it read the MB in 90 ms. The [next version](#pixels-instead-of-messages) decodes it before the click.

The same with simulated machines, in 3 runs with 100 machines and 4 runs with 3 machines, each with 3 windows and 30 keys. The simulated picture is a white area, so there is little to decode:

| | Second, 100 machines | Third, 100 machines | Second, 3 machines | Third, 3 machines |
|---|---|---|---|---|
| Typed key, until it shows | 242 (239 to 266) | 0.3 (0.1 to 5.5) | 243 (240 to 253) | 0.5 (0.2 to 3.0) |
| Text console, until the prompt | 551 (545 to 607) | 5.4 (2.1 to 15) | 596 (550 to 751) | 12 (3.4 to 51) |
| Picture, after the window is built | 736 (730 to 749) | 14 (11 to 81) | 743 (736 to 798) | 30 (13 to 124) |
| Window opened again after 8 s, until the picture | 741 (734 to 792) | 14 (7.4 to 15) | 746 (735 to 807) | 17 (13 to 140) |
| Window opened again after 0.5 s, until the picture | 735 (731 to 763) | 13 (6.9 to 13) | 745 (733 to 785) | 18 (7.3 to 45) |
| Window, until it is built | 124 (80 to 332) | 127 (81 to 330) | 236 (96 to 728) | 263 (104 to 874) |
| Details, after a start without saved readings | 4706 (4455 to 5351) | 4135 (3942 to 4263) | 2537 (2449 to 2779) | 1674 (1456 to 2038) |
| Freezes over 50 ms, sum per run | 1389 (1130 to 2289) | 1281 (1188 to 1457) | 2007 (1161 to 2618) | 2933 (1042 to 3688) |

The load of the computer was 15 to 53 on 32 CPUs. The differences for building the window and for the freezes are within the noise: virt-manager does that work itself. One run of the second version with 3 machines stopped at a timeout of the test in its third window. The cause was not examined.

Until a client learns of a new session, 48 ms (12 to 102) pass instead of 3617 ms (3074 to 4606), and of a removed one 54 ms (38 to 80) instead of 3843 ms (3011 to 4551), in 8 runs each. Sortie looks at the session directory every 100 ms instead of listing it every 5 s.

On the Grok VM, the readings used 0.136 s of CPU time in 20.5 s, or 0.7% of a core, and sent about 130 bytes per second. With 100 simulated machines, the server used 0.9 to 1.2% of a core here and 122 MiB of memory, and the second version 1.5 to 1.9% and 60 to 69 MiB.

### Pictures that were not ready

Three faults showed only once the test waited for pixels, opened windows again and had more than 8 machines. Before, it had counted a display as shown when it was connected.

- TigerVNC answers the first request with the pointer and the screen layout, without pixels, and takes the request as answered. A viewer asks again, and Sortie now does too. Until then no picture came, and each machine held one of the 8 places for fetching them.
- A click while the picture was on its way opened a second connection, and both competed for the tunnel. The click now waits for the first.
- Opening a window again at once took 6.9 s, against 3.0 s in the second version. TigerVNC sends a finer picture after the first one. When the window closed, the rest of it was still on its way and delayed the next connection by 2.6 s. The third version kept the connection and recorded what the server sent, up to 8 MiB, for the next window.

## Pixels instead of messages

The third version was slow as soon as the desktop had a real picture that changed. The tests had not shown it, because their desktop was a white area. They now use a photo with text of 1920x1200 pixels, change it completely, and compare 1000 points of the window with it.

The fourth version decodes the display in Sortie. virt-manager with one Grok VM, median (minimum to maximum) of 4 alternating runs, in ms:

| | Second | Fourth |
|---|---|---|
| Picture, after the window is built | 5416 (2504 to 6857) | 139 (119 to 176) |
| Change of the whole desktop, until it shows (12 changes) | 4747 (984 to 7361) | 691 (605 to 1071) |
| Window opened again 8 s after such a change, until it shows | 6068 (2980 to 7666) | 66 (58 to 213) |
| Window opened again after 0.5 s, until the picture | 6099 (3873 to 7624) | 67 (57 to 202) |
| Freezes over 50 ms per change | 1101 (0 to 3671) | 0 |

A change cannot take less than a round trip of 238 ms, plus the time in which the machine draws, encodes and sends it.

The same with 3 simulated machines, in 4 alternating runs with 3 windows each:

| | Second | Third | Fourth |
|---|---|---|---|
| Picture, after the window is built | 1734 (1036 to 10427) | 980 (440 to 2318) | 154 (56 to 628) |
| Change of the whole desktop, until it shows (36 changes) | 1459 (346 to 13368) | 745 (477 to 8337) | 272 (207 to 317) |
| Window opened again 8 s after such a change, until it shows | 1799 (1227 to 8833) | 4546 (2216 to 32997) | 172 (66 to 224) |
| Window opened again after 0.5 s, until the picture | 1424 (1091 to 4461) | 5143 (2614 to 22846) | 122 (62 to 669) |
| Freezes over 50 ms per change | 1145 (0 to 12920) | 586 (0 to 9352) | 0 (0 to 129) |

With 100 simulated machines, the fourth version showed the picture after 227 ms (80 to 284), and a window opened again after 160 ms (69 to 214) and 67 ms (60 to 158), in 3 runs. The server then used 1.2 GB of memory, of which 0.9 GB are the pictures, and a quarter of a core while the desktop of all 100 machines changed.

Other work kept the computer at a load of 150 to 420 on 32 CPUs during these runs. The test ran in a control group of its own, which got its share of the CPUs. Times are still longer than on an idle computer: the first window took 0.8 s to build instead of 0.3 s.

Five causes:

- **virt-manager's decoder.** Its viewer took 142 ms (80 to 961) to show a change of the whole desktop after the last byte, and 21 ms (2 to 109) for one more word. When Sortie decodes and sends plain pixels, that is 38 ms (25 to 85) and 0.8 ms (0.4 to 26), in 50 large and 140 small changes. The record of the third version was worse. In one run, 12 changes took 4.3 s to replay and the finished screen 64 ms. The viewer takes the whole screen in 8 ms as rows of 64 lines, and in 45 ms as one rectangle.
- **The first redraw.** virt-manager redraws a window whenever its viewer finds nothing to read, and after each rectangle. Sortie needed 60 to 78 ms to assemble the picture and sent it in rows, so virt-manager first painted a black window, which took 37 to 250 ms. The first picture now is one rectangle, and starts at once. A send buffer of 8 MB keeps the viewer reading: in 40 tries each, it found nothing to read 20 times per picture with the default buffer, and 0 times with this one (medians). In single traces, a window opened again showed its picture after 70 ms instead of 143 ms.
- **The wrong JPEG quality.** Sortie asks distant servers for low quality first, and judged the distance by the time until the server's greeting. Over SSH the greeting arrives together with the opened channel, so every server counted as near. A change took 988 KB instead of 272 KB.
- **A resting connection.** When the tunnel's TCP has sent nothing for a little more than a round trip, it begins again with 12 KB per round trip. Sortie now makes the server answer a fence every 100 ms while the display is in use. From the command that changes the desktop until the last byte, 0.59 s (0.46 to 0.71) passed instead of 1.5 s (0.61 to 4.3), in 24 changes each.
- **Late sharpening.** TigerVNC improves the JPEG areas only as fast as it believes the connection to be. With the fences, the whole desktop was sharp after 3.7 to 5.9 s. Without them it was not after 20 s, in 6 changes each. 12 changes during the sharpening still took 0.46 to 0.57 s.

The picture of a closed window now stays up to date: Sortie asks for changes one second after the last ones, and later while the display keeps changing, up to 10 times as long as they took to arrive, or 10 ms per MiB of all pictures.

### Not kept

- Sharpening by Sortie, which fetched JPEG areas again in high quality. With the fences TigerVNC does it itself, and the two disturbed each other.
- The picture for the viewer prepared before it asks. The viewer found nothing to read as often as without.

## Other findings

### Many machines

The run with 100 machines showed three faults of the display:

- The server used 1.17 GB of memory for 0.5 GB of pictures, since Go lets the heap grow to twice its live size. Sortie now lets it grow by a quarter. With the same number of pictures, that is 0.6 GB.
- A display opened before its picture was ready was closed after its window. Sortie now keeps it like the others.
- Pictures stopped at a fixed 512 MiB, or 58 machines, and the others connected to their VNC server every 30 s without any use. The limit now grows with the memory of the computer, and a machine beyond it does not connect.

### Details that never came

virt-manager reads the description of a machine in one thread and registers the machine later. An event in between is lost: it logs an unknown event, lists all machines again and reads the description once more, for a copy that it discards. The machine then keeps the empty details of the start until its next event. When provoked, this happened in 9 of 12 starts. Sortie now repeats an event after 0.25 to 16 s until the client has read the description outside such a listing, and it happened in none of 12.

### Connecting over tailcat

`sortie exec` of an empty command on the Grok VM took 4.40 s, of which:

| Step | ms |
|---|---|
| Download the list of relays | 970 |
| Connect to the relay | 670 |
| Tunnel and TCP connection | 470 |
| SSH handshake, six round trips | 1420 |
| Command and disconnect | 760 |

Sortie now keeps the list of relays for a day, and the command took 3.43 s (medians of 6 alternating runs).

## What remains

The remaining freezes contain no wait for Sortie. virt-manager builds a window in one step of 85 to 170 ms, and loads the operating system database of libosinfo for the first one, which takes another 190 to 250 ms. Only the details page of a window uses that database, so no answer of Sortie can make virt-manager load it earlier. Its start takes about 300 ms before the list appears.

A key or click on the desktop of a machine takes a round trip, since only the machine knows what it changes. The text console shows typed characters earlier.

Starting it with `OSINFO_SYSTEM_DIR` set to a directory with 10 distributions instead of 54 vendors cut that load to 120 to 170 ms. The gain is too small for another setup step.

## Not done

- **Answers to clients from a cache.** They take well under 1 ms already, see above.
- **A picture in advance from other servers than TigerVNC.** Some end when a client leaves or accept only one.
- **Fewer round trips in the SSH handshake.** The Go library asks for the allowed methods and offers the key before it signs. Saved readings already cover the start.
- **A picture for the next window while one is in use.** It was tried before the display of a closed window was kept. It competed with the open display for the tunnel and was often late.
- **Saving the first reading in `sortie run`.** It connects to a new machine at the same time as `sortie libvirt`.
- **A display error shown by virt-manager.** Its dialog blocks the window, and it then reconnects without end.

[Open sessions in virt-manager](../sessions/libvirt.md) · [Documentation](../README.md)
