# What a Grok launch leaves to the agent

Tested 2026-12-23. The [launch prompt](../project/architecture.md#cloud-agents) asks the agent to run the SSH bootstrap, hold the VM and report failure. Read-only calls (`ListBackgroundComposers`, `GetBackgroundComposerConversation`) covered 417 Sortie launches since 2026-12-12. Thirty-two disposable shell VMs tested boot configuration. All were removed and the environment again matched the original.

## Recorded launches

| Task | Result |
|---|---|
| Run the bootstrap as written | All 67 connected launches since 2026-12-21 ran the exact command |
| Hold the VM | 2 of 339 agents that ran the bootstrap needed a follow-up |
| Accept the request | 29 of 72 launches on 2026-12-21 and 22 never ran the bootstrap. 27 of them replied `DECLINED`. All 24 on 2026-12-23 ran it |
| Start promptly | VM boot took 26 s (median). The agent then took 99 s (81 to 116) before running the bootstrap |

Refusals and delay followed the repository, not the prompt. With the same text, one repository had 247 of 247 launches run the bootstrap, most within 10 s. Another accounted for 28 of the 29 failures and nearly all the slow starts. Its agents read account memory and tool listings first. The cause was not isolated.

`rm` deletes conversations, so successful launches that were later removed are missing and the refusal share is an upper estimate.

## Boot configuration

A `terminals` entry in the personal environment runs without the agent. It needs a `start` key.

- **Timing.** The terminal started 4 s after power-on, the network answered by 8 s.
- **Identity.** `/run/agent-store-fuse/self-store-id` held the agent ID 3 s after the terminal started. Sortie chooses that ID before launch, so both sides can derive the same rendezvous topic from it and a stored seed. The configuration then holds nothing specific to one launch, and an older snapshot stays valid.
- **Staleness.** A write starts a build about a minute later. New VMs use it once it succeeds, about 3 minutes after the write. Two VMs launched before that booted the old configuration. `GetEnvironmentActiveBuild` with `environmentPublicId` returns the build that new VMs boot.
- **Length.** Grok types the command into a shell. A 5 KB command was cut off and never ran. The same script compressed to 1.8 KB ran.

| SSH started by | Launch to ready |
|---|---|
| Agent, before the feature (7 VMs) | 36 to 103 s, median 43 s |
| Boot terminal, prototype (2 VMs) | 19 and 20 s |
| Boot terminal, `--rendezvous=boot` (9 VMs) | 19 to 25 s, median 20 s |

With the boot terminal, the agent's own bootstrap found the running server, started no second one and began the hold.

## Built

[`--rendezvous=boot`](../rendezvous/boot.md), opt-in at first and the default on Grok since 2026-12-25. The prototype opened SSH on every Grok agent of the repository. The feature opens it only for launches Sortie announces. It still opens before the agent can decline, and the agent still holds the VM.

Four more VMs tested it. The first installed the terminal and was ready through its agent in 48 s. Two after the build finished were ready in 20 s, with SSH up 5 to 6 s after power-on. The fourth, launched with `ntfy`, booted the same snapshot. Its terminal started no server and the agent started SSH 43 s after power-on. That launch removed the terminal.

Four VMs then tested a key change. The first installed the terminal and was ready through its agent in 44 s. After the build, a launch with the same key was ready in 20 s. The next used another key while the snapshot still held the first. Its VM stayed closed at boot and was ready through the agent in 33 s. The last used `ntfy`, was ready in 43 s and removed the terminal.

Seven VMs tested one terminal per key. Two replicas and a launch with another key and its own local state installed two terminals and were ready through their agents in 39 and 43 s. After the build, the same three launches ran at once and were ready in 19 to 20 s. An `ntfy` launch removed both terminals. Three more VMs repeated the install, boot and removal after the script was changed to poll ntfy once unless a request fails. The boot launch was ready in 25 s.

Last, launches with another rendezvous stopped removing the terminals. With eight terminals installed (a 26 KB environment), a `boot` launch beside an `ntfy` launch and another after it were ready in 20 s each. `system prune-boot --yes` removed all eight.

These runs used ntfy to announce a launch and return the address. `boot` now announces it with a file written through [Grok's API](grok-sidebar-api.md#what-sortie-uses), gets the address over [tailcat](address-discovery-and-profile-e2e.md#replacing-ntfy-as-the-default) and is [ready sooner](grok-sidebar-api.md#trials).
