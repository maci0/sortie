# What a Grok launch leaves to the agent

2026-12-23. Read-only (`ListBackgroundComposers`, `GetBackgroundComposerConversation`) on 417 Sortie launches since 2026-12-12; 32 disposable shell VMs tested boot config (removed, env restored). [Launch prompt](../project/architecture.md#cloud-agents)

## Recorded launches

- **Exact bootstrap:** 67/67 connected launches since 2026-12-21 ran exact cmd.
- **Hold:** 2/339 bootstrap-running agents needed a follow-up.
- **Accept:** 29/72 on 2026-12-21–22 never ran bootstrap (27 `DECLINED`); 24/24 on 2026-12-23 ran it.
- **Delay:** VM boot 26 s median; agent +99 s (81–116) pre-bootstrap.

Refusals/delay tracked repo, not prompt: 1 repo ran 247/247 (most <10 s); another caused 28/29 failures + nearly all slow starts (agents read account memory/tool lists first; cause unisolated). `rm` deletes convs → removed successes absent → refusal rate is upper bound.

## Boot configuration

Personal-env `terminals` run w/o agent (needs `start` key):
- **Timing:** terminal +4 s post-power-on; net +8 s.
- **Identity:** `/run/agent-store-fuse/self-store-id` had pre-chosen agent ID +3 s post-terminal → both sides derive topic from ID + stored seed w/o per-launch config (old snapshots stay valid).
- **Staleness:** writes build after ~1 m, active ~3 m (2 earlier launches booted old snapshot). `GetEnvironmentActiveBuild` (`environmentPublicId`) reports active build.
- **Length:** typed into shell; 5 KB truncated, 1.8 KB compressed ran.

Launch→ready: agent pre-feature (7 VMs) 36–103 s (median 43 s); boot terminal prototype (2 VMs) 19, 20 s; `--rendezvous=boot` (9 VMs) 19–25 s (median 20 s). Agent bootstrap detected running SSH & went straight to holding.

## Built

[`--rendezvous=boot`](../rendezvous/boot.md) (opt-in initially, Grok default 2026-12-25): unlike the prototype, opens SSH only for Sortie-announced launches (pre-decline; agent still holds).

Validation (initially ntfy):
- **Initial (4):** 1st installed terminal (agent 48 s); 2 post-build 20 s (SSH 5–6 s post-boot); 4th (`ntfy`) closed at boot, agent 43 s, removed terminal.
- **Key change (4):** install 44 s → same key 20 s → new key on old snapshot closed at boot, agent 33 s → `ntfy` 43 s, removed terminal.
- **Multi-key (10):** 2 replicas + 2nd key installed 2 terminals (agent 39/43 s) → post-build 3 concurrent 19–20 s → `ntfy` removed both; 3 more post-single-poll ntfy 25 s.
- **Preserve:** w/ 8 terminals (26 KB env), `boot` beside/after `ntfy` 20 s each; `system prune-boot --yes` removed all 8.

`boot` now announces via [Grok file API](grok-sidebar-api.md#what-sortie-uses), returns addr via [tailcat](address-discovery-and-profile-e2e.md#replacing-ntfy-as-the-default) ([trials](grok-sidebar-api.md#trials)).
