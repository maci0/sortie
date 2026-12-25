# What a Grok launch leaves to the agent

Tested 2026-12-23. Read-only calls (`ListBackgroundComposers`, `GetBackgroundComposerConversation`) covered 417 Sortie launches since 2026-12-12; 32 disposable shell VMs tested boot config (all removed, environment restored). [Launch prompt](../project/architecture.md#cloud-agents)

## Recorded launches

| Task | Result |
|---|---|
| Run the bootstrap as written | All 67 connected launches since 2026-12-21 ran the exact command |
| Hold the VM | 2 of 339 agents that ran the bootstrap needed a follow-up |
| Accept the request | 29 of 72 launches on 2026-12-21 and 22 never ran the bootstrap. 27 of them replied `DECLINED`. All 24 on 2026-12-23 ran it |
| Start promptly | VM boot took 26 s (median). The agent then took 99 s (81 to 116) before running the bootstrap |

Refusals and delay tracked the repository, not the prompt: one repo ran 247/247 (most <10 s); another caused 28/29 failures and nearly all slow starts (agents read account memory/tool lists first; cause unisolated). Because `rm` deletes conversations, removed successes are absent and the refusal rate is an upper bound.

## Boot configuration

Personal-environment `terminals` run without the agent, requiring a `start` key.

- **Timing:** terminal started 4 s after power-on; network ready by 8 s.
- **Identity:** `/run/agent-store-fuse/self-store-id` held the pre-chosen agent ID 3 s after terminal start, letting both sides derive the rendezvous topic from it + stored seed with no per-launch config (older snapshots stay valid).
- **Staleness:** writes trigger a build after ~1 min, active on new VMs after ~3 min (2 earlier launches booted the old snapshot). `GetEnvironmentActiveBuild` (`environmentPublicId`) reports the active build.
- **Length:** Grok types commands into a shell; a 5 KB command truncated, while the same script compressed to 1.8 KB ran.

| SSH started by | Launch to ready |
|---|---|
| Agent, before the feature (7 VMs) | 36 to 103 s, median 43 s |
| Boot terminal, prototype (2 VMs) | 19 and 20 s |
| Boot terminal, `--rendezvous=boot` (9 VMs) | 19 to 25 s, median 20 s |

With boot terminals, the agent's bootstrap detected the running server and went straight to holding.

## Built

[`--rendezvous=boot`](../rendezvous/boot.md) (opt-in initially, Grok default since 2026-12-25): unlike the prototype, opens SSH only for Sortie-announced launches (still before the agent can decline; agent still holds the VM).

Validation runs (initially using ntfy):
- **Initial (4 VMs):** 1st installed terminal (agent-ready 48 s); 2 post-build VMs ready in 20 s (SSH up 5–6 s post-boot); 4th (`ntfy`) stayed closed at boot, agent-ready 43 s, removed terminal.
- **Key change (4 VMs):** install 44 s → same key 20 s → new key on old snapshot stayed closed at boot, agent-ready 33 s → `ntfy` 43 s, removed terminal.
- **Multi-key (10 VMs):** 2 replicas + 2nd key installed 2 terminals (agent-ready 39/43 s) → post-build all 3 concurrent ready in 19–20 s → `ntfy` removed both; 3 more VMs after single-poll ntfy change ready in 25 s.
- **Preserve across other channels:** with 8 terminals (26 KB env), `boot` alongside/after `ntfy` ready in 20 s each; `system prune-boot --yes` removed all 8.

`boot` now announces via [Grok's file API](grok-sidebar-api.md#what-sortie-uses) and returns the address via [tailcat](address-discovery-and-profile-e2e.md#replacing-ntfy-as-the-default) ([faster trials](grok-sidebar-api.md#trials)).
