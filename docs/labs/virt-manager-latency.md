# Latency of virt-manager on distant machines

2026-12-25, virt-manager 5.1.0, libvirt 12.10.0 (Linux). [`scripts/e2e/virt_manager.py`](../testing/README.md#virt-manager-latency) drove unmodified virt-manager on hidden display vs local sshd + TigerVNC behind 238 ms RTT (matching Grok VM), alternating versions on shared busy host. Only [Ready before the click](#ready-before-the-click) & [Pixels instead of messages](#pixels-instead-of-messages) used a Grok VM; others used local relay.

## Results

Median (min–max), ms. 3 machines (4 runs×3 windows; window-build diffs = noise):

|Metric|0.36.0|Changed|
|---|---|---|
|Slowest UI libvirt call/run|485.8 (484.6–493.1)|0.5 (0.3–0.7)|
|Text console→1st output|2493 (2483–2614)|554 (545–580)|
|Window built|162 (84–342)|117 (88–320)|
|Window→display conn|669 (577–851)|605 (578–824)|
|Freezes >50 ms sum/run|2427 (2284–3053)|1026 (992–1377)|

100 machines (3 runs×3 windows; last 2 rows = 100 nets/pools absent in 0.36.0):

|Metric|0.36.0|Changed|
|---|---|---|
|Until all read|22770 (22743–22834)|7589 (7558–7657)|
|Freezes >50 ms list→last|0|0|
|Slowest UI libvirt call/run|484.6 (484.0–486.0)|1.2 (1.1–3.3)|
|Click NIC|n/a|20.5 (7.0–44.1)|
|Connection Details|47 (36–69)|91 (75–114)|

## Causes

- **Display:** virt-manager blocks UI on display conn; Sortie replies before opening VNC.
- **Console:** reused readings SSH + PTY w/o waiting; shell now [waits ready](#ready-before-the-click).
- **Readings:** concurrency 8→32 (above)→128.
- **Nets/pools:** unknown-object events forced full relist (2,076 pool objs, 2.4 s freezes across 100 machines); Sortie pre-declares inactive then activates.
- **Events:** spaced 20 ms/machine (eliminated 134 ms freezes; 5 ms cut 100-machine detail arrival 4.1→2.6 s but caused ≤347 ms freezes across 3 runs).

## Connecting less and waiting less

`First` (Changed above) vs `Second` (128 concurrent connects, persisted readings, batched Grok status). Libvirt client, s, median (min–max) alternating:

|Case|First|Second|
|---|---|---|
|122 tunnels→all read (6)|12.17 (12.15–12.21)|3.63 (3.53–3.65)|
|Same, details at next start (3)|12.16 (12.16–12.20)|0.01 (0.01–0.01)|
|50/120 live (70 lost)→50 read (1)|23.51|3.62|

64 concurrent: row 1 = 6.43 s (3 starts). Server CPU until ready: 2.7–4.0 s regardless of concurrency.

virt-manager, 100 SSH machines, ms, median (min–max) 3 alternating runs:

|Metric|First|Second|Second + saved|
|---|---|---|---|
|List appears|303 (300–355)|353 (353–381)|688 (406–716)|
|All details shown|7520 (7518–7552)|4445 (4424–4476)|688 (406–717)|
|Freezes >50 ms list→last|0|0|0|
|Slowest UI call/run|1.5 (1.2–4.4)|0.8 (0.6–0.9)|1.5 (0.6–1.6)|

Saved readings delay list (virt-manager loads details alongside); w/o them, ~2 s = 20 ms event spacing. Window/display/console unchanged. 647 Grok agent states: 0.5 s (1st 1.2 s; 5 calls, 1 account). Caching client replies unhelpful: 100 machines median RPC 0.01–0.07 ms (all-domain stats 0.67 ms); server CPU 1.3% core (100 SSH), 4% (122 tunnels). 122 tunnels = 1.4 GB RAM (30-tunnel heap: 77% fixed `wireguard-go` Linux rx buffers, 128×64 KiB, unconfigurable).

## Ready before the click

`Third`: pre-opens shell + initial display frame/machine, retains closed displays, local terminal echo prediction (vs `Second`). 1 Grok VM, ms, median (min–max) 5 alternating runs×10 keys:

|Metric|Second|Third|
|---|---|---|
|Typed key→shown|252 (228–361)|0.4 (0.2–27)|
|Text console→prompt|1548 (635–2821)|19 (16–26)|
|Picture post-build|2347 (2195–7567)|125 (106–162)|
|Reopen 8 s→picture|2985 (2126–7448)|147 (119–172)|
|Reopen 0.5 s→picture|2824 (1200–5575)|158 (116–174)|
|Window built|302 (267–320)|251 (239–324)|
|Details (no saved)|4461 (4140–4659)|3078 (2849–3129)|
|Freezes >50 ms sum/run|900 (735–1582)|721 (596–853)|

1920×1200 frame (~1 MB) took 1–5 s over tunnel; most of 125 ms = virt-manager decode (90 ms read). [Fourth](#pixels-instead-of-messages) decodes pre-click.

Simulated (white desktop, minimal decode): 3 runs×100 & 4 runs×3 machines, 3 windows & 30 keys each (ms):

|Metric|2nd (100)|3rd (100)|2nd (3)|3rd (3)|
|---|---|---|---|---|
|Typed key|242 (239–266)|0.3 (0.1–5.5)|243 (240–253)|0.5 (0.2–3.0)|
|Console→prompt|551 (545–607)|5.4 (2.1–15)|596 (550–751)|12 (3.4–51)|
|Picture post-build|736 (730–749)|14 (11–81)|743 (736–798)|30 (13–124)|
|Reopen 8 s|741 (734–792)|14 (7.4–15)|746 (735–807)|17 (13–140)|
|Reopen 0.5 s|735 (731–763)|13 (6.9–13)|745 (733–785)|18 (7.3–45)|
|Window built|124 (80–332)|127 (81–330)|236 (96–728)|263 (104–874)|
|Details (no saved)|4706 (4455–5351)|4135 (3942–4263)|2537 (2449–2779)|1674 (1456–2038)|
|Freezes >50 ms sum/run|1389 (1130–2289)|1281 (1188–1457)|2007 (1161–2618)|2933 (1042–3688)|

Host load 15–53 / 32 CPUs; build/freeze diffs = noise. 1 `Second` 3-machine run hit window-3 timeout (uninvestigated). 100 ms session-dir poll (vs 5 s list) cut discovery (8 runs): 48 ms (12–102) vs 3617 ms (3074–4606) new; 54 ms (38–80) vs 3843 ms (3011–4551) removal. Grok VM readings: 0.136 s CPU / 20.5 s (0.7% core, ~130 B/s). 100 sim: `Third` 0.9–1.2% core, 122 MiB vs `Second` 1.5–1.9%, 60–69 MiB.

### Pictures that were not ready

Checking actual pixels (>8 machines, reopens) found 3 bugs (prior tests stopped at connect):

- TigerVNC answers 1st req w/ cursor/layout only (no pixels), considers satisfied → blocks all 8 prefetch slots; Sortie now re-requests like a viewer.
- Click during prefetch opened competing conn; clicks now wait on in-flight prefetch.
- Immediate reopen took 6.9 s vs `Second` 3.0 s (TigerVNC trailing hi-res refinement delayed next conn 2.6 s); `Third` kept conn & buffered ≤8 MiB.

## Pixels instead of messages

`Third` slowed on real changing desktops (missed by white desktop). Updated tests swap 1920×1200 photo+text & verify 1,000 sampled pixels. `Fourth` decodes VNC in Sortie. 1 Grok VM, ms, median (min–max) 4 alternating runs (floor: 238 ms RTT + remote draw/encode/tx):

|Metric|Second|Fourth|
|---|---|---|
|Picture post-build|5416 (2504–6857)|139 (119–176)|
|Full change→shown (12)|4747 (984–7361)|691 (605–1071)|
|Reopen 8 s post-change|6068 (2980–7666)|66 (58–213)|
|Reopen 0.5 s|6099 (3873–7624)|67 (57–202)|
|Freezes >50 ms/change|1101 (0–3671)|0|

3 simulated machines, 4 alternating runs×3 windows (ms):

|Metric|Second|Third|Fourth|
|---|---|---|---|
|Picture post-build|1734 (1036–10427)|980 (440–2318)|154 (56–628)|
|Full change (36)|1459 (346–13368)|745 (477–8337)|272 (207–317)|
|Reopen 8 s|1799 (1227–8833)|4546 (2216–32997)|172 (66–224)|
|Reopen 0.5 s|1424 (1091–4461)|5143 (2614–22846)|122 (62–669)|
|Freezes >50 ms/change|1145 (0–12920)|586 (0–9352)|0 (0–129)|

100 sim (3 runs): `Fourth` picture 227 ms (80–284), reopens 160 ms (69–214) & 67 ms (60–158); 1.2 GB RAM (0.9 GB pictures), 0.25 core w/ all 100 changing. Host load 150–420 / 32 CPUs (isolated cgroup; 1st window 0.8 s vs 0.3 s idle).

5 causes:
- **virt-manager decoder:** 142 ms (80–961) full-screen post-last-byte, 21 ms (2–109) 1 word; decoded pixels cut to 38 ms (25–85) & 0.8 ms (0.4–26) across 50 large / 140 small (`Third` replay took 4.3 s for 12 changes vs 64 ms final frame). 64-line strips: 8 ms vs 45 ms 1 rect.
- **First redraw:** virt-manager repaints on read stall & per rect. 60–78 ms assembly + strips caused 37–250 ms black paint. Sending 1st frame immediately as 1 rect w/ 8 MB send buf cut stalls 20→0/frame (medians, 40 tries), reopen 143→70 ms (single traces).
- **Wrong JPEG quality:** RTT from server greeting misclassified distant SSH as local (greeting arrives w/ channel open) → 988 KB vs 272 KB/change.
- **Idle TCP cwnd collapse:** tunnel TCP resets to 12 KB/RTT >1 RTT idle. 100 ms VNC fences while open cut desktop-change tx 1.5 s (0.61–4.3)→0.59 s (0.46–0.71) across 24 changes.
- **Late sharpening:** TigerVNC sharpens JPEG by link-speed est. Fences sharpened in 3.7–5.9 s (vs >20 s w/o, 6 changes each); 12 changes during sharpening stayed 0.46–0.57 s.

Closed-window bg polls: 1 s post-change, backing off under sustained updates up to 10× tx time or 10 ms/MiB of all pictures.

### Not kept

- Client-side high-quality JPEG re-requests (conflicted w/ TigerVNC fence sharpening).
- Pre-encoding viewer frames before request (didn't cut read stalls).

## Other findings

### Many machines

100-machine runs exposed 3 display issues:
- Go 2× heap growth used 1.17 GB for 0.5 GB pictures; 25% growth → 0.6 GB.
- Displays opened pre-prefetch closed on window close; now retained.
- Fixed 512 MiB cap (58 machines) left extras reconnecting VNC /30 s unused; cap now scales w/ host RAM, overflow skips bg VNC.

### Details that never came

virt-manager reads domain XML in 1 thread, registers later; intervening event dropped (unknown event → relist → discards XML), leaving empty details until next event (9/12 provoked starts). Repeating events w/ 0.25–16 s backoff until read outside listing fixed it (0/12).

### Connecting over tailcat

Empty `sortie exec` on Grok VM: 4.40 s = download relay list 970 ms + connect relay 670 + tunnel/TCP 470 + SSH handshake (6 RTTs) 1420 + cmd/disconnect 760. 24 h relay-list cache → 3.43 s (medians, 6 alternating runs).

## What remains

virt-manager freezes: 85–170 ms window build + 190–250 ms one-time `libosinfo` load (details page only) + ~300 ms startup pre-list. Desktop input = 1 RTT (console echoes locally). Trimming `OSINFO_SYSTEM_DIR` 54 vendors→10 distros cut libosinfo to 120–170 ms (too small for setup).

## Not done

- **Cached client replies:** already <1 ms.
- **Prefetching non-TigerVNC:** some exit on disconnect or allow 1 viewer.
- **Fewer SSH RTTs:** Go SSH queries methods & probes keys pre-sign; saved readings cover startup.
- **Pre-fetching other window while viewing:** competed for tunnel bw.
- **Saving 1st reading in `sortie run`:** races `sortie libvirt` connect.
- **Forwarding display errors to virt-manager:** dialog blocks window & triggers endless reconnects.

[virt-manager](../sessions/libvirt.md) · [Docs](../README.md)
