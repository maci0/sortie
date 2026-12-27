# Latency of virt-manager on distant machines

Tested 2026-12-25 with virt-manager 5.1.0 and libvirt 12.10.0 on Linux. [`scripts/e2e/virt_manager.py`](../testing/README.md#virt-manager-latency) drove unmodified virt-manager on a hidden display against a local sshd and TigerVNC behind a 238 ms RTT delay (matching a Grok VM), alternating versions on a shared busy host. Only [Ready before the click](#ready-before-the-click) and [Pixels instead of messages](#pixels-instead-of-messages) used a Grok VM; other tunnels used a local relay.

## Results

Median (min–max), ms:

| | 0.36.0 | Changed |
|---|---|---|
| Slowest libvirt call in UI, per run | 485.8 (484.6 to 493.1) | 0.5 (0.3 to 0.7) |
| Text console, until first output | 2493 (2483 to 2614) | 554 (545 to 580) |
| Machine window, until built | 162 (84 to 342) | 117 (88 to 320) |
| Machine window, until display connected | 669 (577 to 851) | 605 (578 to 824) |
| Freezes >50 ms, sum per run | 2427 (2284 to 3053) | 1026 (992 to 1377) |

3 machines, 4 runs × 3 windows; window-build differences are within noise.

| 100 machines | 0.36.0 | Changed |
|---|---|---|
| Until all read | 22770 (22743 to 22834) | 7589 (7558 to 7657) |
| Freezes >50 ms from list to last reading | 0 | 0 |
| Slowest libvirt call in UI, per run | 484.6 (484.0 to 486.0) | 1.2 (1.1 to 3.3) |
| Click on NIC | no such page | 20.5 (7.0 to 44.1) |
| Connection Details | 47 (36 to 69) | 91 (75 to 114) |

3 runs × 3 windows; the last two rows reflect 100 networks and pools absent in 0.36.0.

## Causes

- **Display:** virt-manager blocks UI on display connect; Sortie now replies before opening VNC.
- **Console:** reused the readings SSH connection and requested a PTY without waiting; a shell now [waits ready](#ready-before-the-click).
- **Readings:** concurrency raised 8 → 32 (tables above) → 128.
- **Networks and pools:** unknown-object events forced virt-manager to relist everything (2,076 pool objects, 2.4 s freezes across 100 machines); Sortie now pre-declares them inactive then activates.
- **Events:** spaced 20 ms apart between machines (eliminated 134 ms freezes; 5 ms cut 100-machine detail arrival from 4.1 s to 2.6 s but caused up to 347 ms freezes across 3 runs).

## Connecting less and waiting less

Compares the changed version above (`First`) with `Second` (128 concurrent connects, persisted readings, batched Grok agent status).

Seconds, libvirt client, median (min–max) of alternating runs:

| | First | Second |
|---|---|---|
| 122 machines over tunnels, until all read (6 starts) | 12.17 (12.15 to 12.21) | 3.63 (3.53 to 3.65) |
| Same, until details known at next start (3 starts) | 12.16 (12.16 to 12.20) | 0.01 (0.01 to 0.01) |
| 50 machines among 70 lost, until the 50 read (1 start) | 23.51 | 3.62 |

At 64 concurrent connects, row 1 took 6.43 s (3 starts). Server CPU time until ready stayed 2.7–4.0 s regardless of concurrency.

virt-manager with 100 SSH machines, median (min–max) of 3 alternating runs, ms:

| | First | Second | Second, with saved readings |
|---|---|---|---|
| Until list appears | 303 (300 to 355) | 353 (353 to 381) | 688 (406 to 716) |
| Until all details shown | 7520 (7518 to 7552) | 4445 (4424 to 4476) | 688 (406 to 717) |
| Freezes >50 ms from list to last reading | 0 | 0 | 0 |
| Slowest libvirt call in UI, per run | 1.5 (1.2 to 4.4) | 0.8 (0.6 to 0.9) | 1.5 (0.6 to 1.6) |

Saved readings delay initial list because virt-manager loads details alongside it; without them, ~2 s comes from the 20 ms inter-machine event spacing. Window/display/console open times were unchanged.

Reading 647 Grok agent states took 0.5 s (first call 1.2 s; 5 calls on one account).

Caching client replies would not help: with 100 machines, median RPC took 0.01–0.07 ms (all-domain stats 0.67 ms); server CPU was 1.3% of a core (100 SSH) and 4% (122 tunnels).

122 tunnels used 1.4 GB RAM (heap profile of 30: 77% fixed `wireguard-go` Linux receive buffers, 128 × 64 KiB packets, unconfigurable).

## Ready before the click

`Third` pre-opens a shell and initial display frame per connected machine, retains closed-window displays, and predicts terminal echo locally (compared against `Second`).

virt-manager with 1 Grok VM, median (min–max) of 5 alternating runs × 10 keys, ms:

| | Second | Third |
|---|---|---|
| Typed key, until shown | 252 (228 to 361) | 0.4 (0.2 to 27) |
| Text console, until prompt | 1548 (635 to 2821) | 19 (16 to 26) |
| Picture, after window built | 2347 (2195 to 7567) | 125 (106 to 162) |
| Window reopened after 8 s, until picture | 2985 (2126 to 7448) | 147 (119 to 172) |
| Window reopened after 0.5 s, until picture | 2824 (1200 to 5575) | 158 (116 to 174) |
| Window, until built | 302 (267 to 320) | 251 (239 to 324) |
| Details, start without saved readings | 4461 (4140 to 4659) | 3078 (2849 to 3129) |
| Freezes >50 ms, sum per run | 900 (735 to 1582) | 721 (596 to 853) |

The 1920×1200 frame (~1 MB) took 1–5 s over the tunnel; most of the 125 ms was virt-manager decoding it (90 ms read). [Fourth](#pixels-instead-of-messages) decodes before the click.

Simulated machines (white desktop, minimal decode): 3 runs × 100 machines and 4 runs × 3 machines, 3 windows and 30 keys each:

| | Second, 100 machines | Third, 100 machines | Second, 3 machines | Third, 3 machines |
|---|---|---|---|---|
| Typed key, until shown | 242 (239 to 266) | 0.3 (0.1 to 5.5) | 243 (240 to 253) | 0.5 (0.2 to 3.0) |
| Text console, until prompt | 551 (545 to 607) | 5.4 (2.1 to 15) | 596 (550 to 751) | 12 (3.4 to 51) |
| Picture, after window built | 736 (730 to 749) | 14 (11 to 81) | 743 (736 to 798) | 30 (13 to 124) |
| Window reopened after 8 s, until picture | 741 (734 to 792) | 14 (7.4 to 15) | 746 (735 to 807) | 17 (13 to 140) |
| Window reopened after 0.5 s, until picture | 735 (731 to 763) | 13 (6.9 to 13) | 745 (733 to 785) | 18 (7.3 to 45) |
| Window, until built | 124 (80 to 332) | 127 (81 to 330) | 236 (96 to 728) | 263 (104 to 874) |
| Details, start without saved readings | 4706 (4455 to 5351) | 4135 (3942 to 4263) | 2537 (2449 to 2779) | 1674 (1456 to 2038) |
| Freezes >50 ms, sum per run | 1389 (1130 to 2289) | 1281 (1188 to 1457) | 2007 (1161 to 2618) | 2933 (1042 to 3688) |

Host load was 15–53 on 32 CPUs; window-build and freeze differences are noise (virt-manager's own work). One `Second` 3-machine run hit a test timeout on window 3 (uninvestigated).

Polling the session dir every 100 ms (vs listing every 5 s) cut client discovery latency (8 runs each) to 48 ms (12–102) vs 3617 ms (3074–4606) for new sessions, and 54 ms (38–80) vs 3843 ms (3011–4551) for removals.

On the Grok VM, readings used 0.136 s CPU in 20.5 s (0.7% of a core, ~130 B/s). With 100 simulated machines, `Third` used 0.9–1.2% of a core and 122 MiB RAM vs `Second`'s 1.5–1.9% and 60–69 MiB.

### Pictures that were not ready

Waiting for actual pixels across >8 machines and window reopens exposed three bugs (earlier tests stopped at display connect):

- TigerVNC answers the first request with cursor/layout only (no pixels) and considers it satisfied, blocking all 8 prefetch slots; Sortie now re-requests like a viewer.
- Clicking while prefetching opened a competing connection; clicks now wait for the in-flight prefetch.
- Immediate reopen took 6.9 s vs `Second`'s 3.0 s because TigerVNC's trailing high-res refinement delayed the next connection by 2.6 s; `Third` kept the connection and buffered up to 8 MiB for the next window.

## Pixels instead of messages

`Third` slowed down on real changing desktops (missed by the white test desktop). Updated tests swap a 1920×1200 photo+text image and verify 1,000 sampled pixels.

`Fourth` decodes VNC inside Sortie. virt-manager with 1 Grok VM, median (min–max) of 4 alternating runs, ms:

| | Second | Fourth |
|---|---|---|
| Picture, after window built | 5416 (2504 to 6857) | 139 (119 to 176) |
| Full desktop change, until shown (12 changes) | 4747 (984 to 7361) | 691 (605 to 1071) |
| Window reopened 8 s after change, until shown | 6068 (2980 to 7666) | 66 (58 to 213) |
| Window reopened after 0.5 s, until picture | 6099 (3873 to 7624) | 67 (57 to 202) |
| Freezes >50 ms per change | 1101 (0 to 3671) | 0 |

Floor: one 238 ms RTT plus remote draw, encode, and transmit time.

3 simulated machines, 4 alternating runs × 3 windows:

| | Second | Third | Fourth |
|---|---|---|---|
| Picture, after window built | 1734 (1036 to 10427) | 980 (440 to 2318) | 154 (56 to 628) |
| Full desktop change, until shown (36 changes) | 1459 (346 to 13368) | 745 (477 to 8337) | 272 (207 to 317) |
| Window reopened 8 s after change, until shown | 1799 (1227 to 8833) | 4546 (2216 to 32997) | 172 (66 to 224) |
| Window reopened after 0.5 s, until picture | 1424 (1091 to 4461) | 5143 (2614 to 22846) | 122 (62 to 669) |
| Freezes >50 ms per change | 1145 (0 to 12920) | 586 (0 to 9352) | 0 (0 to 129) |

With 100 simulated machines (3 runs), `Fourth` showed the picture in 227 ms (80–284) and reopens in 160 ms (69–214) and 67 ms (60–158), using 1.2 GB RAM (0.9 GB pictures) and 0.25 CPU core while all 100 desktops changed. Host load was 150–420 on 32 CPUs (test isolated in its own cgroup; first window still took 0.8 s vs 0.3 s idle).

Five causes:

- **virt-manager's decoder:** took 142 ms (80–961) for a full-screen change after the last byte and 21 ms (2–109) for one word; sending decoded pixels cut that to 38 ms (25–85) and 0.8 ms (0.4–26) across 50 large / 140 small changes (`Third`'s replay buffer took 4.3 s for 12 changes vs 64 ms for the final frame). Sending 64-line strips took 8 ms vs 45 ms for one rectangle.
- **First redraw:** virt-manager repaints whenever reads stall and after each rectangle. Assembling in 60–78 ms and sending strips caused an initial 37–250 ms black paint. Sending the first frame immediately as one rectangle with an 8 MB send buffer cut read stalls from 20 to 0 per frame (medians, 40 tries), dropping reopen latency from 143 ms to 70 ms in single traces.
- **Wrong JPEG quality:** gauging RTT from the server greeting misclassified distant SSH servers as local (greeting arrives with channel open), sending 988 KB vs 272 KB per change.
- **Idle TCP cwnd collapse:** tunnel TCP resets to 12 KB/RTT after >1 RTT idle. Sending 100 ms VNC fences while open cut desktop-change transfer from 1.5 s (0.61–4.3) to 0.59 s (0.46–0.71) across 24 changes.
- **Late sharpening:** TigerVNC sharpens JPEG regions based on estimated link speed. Fences sharpened the desktop in 3.7–5.9 s (vs >20 s without, 6 changes each); 12 changes during sharpening stayed 0.46–0.57 s.

Closed-window pictures stay fresh via background polls 1 s after the last change, backing off under sustained updates up to 10× transfer time or 10 ms/MiB of all pictures.

### Not kept

- Client-side high-quality JPEG re-requests (conflicted with TigerVNC's own fence-driven sharpening).
- Pre-encoding viewer frames before requested (did not reduce viewer read stalls).

## Other findings

### Many machines

100-machine runs exposed three display issues:

- Go's default 2× heap growth used 1.17 GB for 0.5 GB of pictures; lowering heap growth to 25% cut it to 0.6 GB.
- Displays opened before prefetch completed were closed on window close; Sortie now retains them.
- A fixed 512 MiB picture cap (58 machines) left extra machines reconnecting VNC every 30 s unused; the cap now scales with host RAM and machines above it skip background VNC connects.

### Details that never came

virt-manager reads domain XML in one thread and registers the domain later; an event in between is dropped (logging an unknown event, relisting, and discarding the re-read XML), leaving empty details until the next event (9/12 provoked starts). Repeating events with 0.25–16 s backoff until read outside a listing eliminated it (0/12).

### Connecting over tailcat

Empty `sortie exec` on the Grok VM took 4.40 s:

| Step | ms |
|---|---|
| Download relay list | 970 |
| Connect to relay | 670 |
| Tunnel and TCP connect | 470 |
| SSH handshake (6 RTTs) | 1420 |
| Command and disconnect | 760 |

Caching the relay list for 24 h cut it to 3.43 s (medians, 6 alternating runs).

## What remains

Remaining freezes are inside virt-manager: 85–170 ms window build plus 190–250 ms one-time `libosinfo` load (only used on the details page) and ~300 ms startup before listing.

Desktop input still costs 1 RTT; the text console echoes locally sooner.

Trimming `OSINFO_SYSTEM_DIR` from 54 vendors to 10 distros cut the libosinfo load to 120–170 ms (too small for extra setup).

## Not done

- **Cached client replies:** calls already take <1 ms.
- **Prefetching non-TigerVNC servers:** some exit on client disconnect or allow only one viewer.
- **Fewer SSH handshake RTTs:** Go's SSH client queries methods and probes keys before signing; saved readings already cover startup.
- **Pre-fetching another window during active viewing:** competed with the open display for tunnel bandwidth.
- **Saving the first reading in `sortie run`:** races with `sortie libvirt` connecting to the new machine.
- **Forwarding display errors to virt-manager:** its error dialog blocks the window and triggers endless reconnects.

[Open sessions in virt-manager](../sessions/libvirt.md) · [Documentation](../README.md)
