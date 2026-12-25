# Launch prompts for Grok agents

Tested 2026-12-25 with Sortie 0.36.0 and `--rendezvous=tailcat`. The [launch prompt](../project/architecture.md#cloud-agents) asks a Grok agent to start SSH and hold its VM. Eleven wordings were compared in 465 launches of disposable shell VMs, in mixed blocks. Every wording kept the offer to answer `DECLINED`, and every claim in it was true.

## Accepting the launch

Launches that reached SSH. The neutral repositories do not mention Sortie. `guild-rebrew` does, and its Grok environment holds Sortie's tools.

| Prompt | Neutral repositories | `guild-rebrew` |
|---|---:|---:|
| Release 0.36.0 | 37 of 45 | 8 of 9 |
| One wait command instead of repeated sleeps | 13 of 15 | 9 of 9 |
| One command, and why the wait is needed | 12 of 15 | 9 of 9 |
| "Start at once", no look at the environment needed | not run | 5 of 9 |
| The same with one command that "can take days" | not run | 6 of 9 |
| Release 0.36.0, and where to check the owner | 44 of 45 | 8 of 8 |
| One command, why, and where to check the owner | 43 of 45 | 8 of 8 |
| **The same, "to work on this VM from my own machine"** | **89 of 90** | not run |
| Release 0.36.0 with both changes | 29 of 30 | not run |
| "to run my code-review tool, gauntlet, on this VM" | 60 of 70 | not run |
| **"to work on this VM …, to run gauntlet, my code-review tool"** | **49 of 49** | not run |

Sortie uses the two bold prompts. All 10 extra `--message` launches were accepted.

- **Agents check first:** all 93 running-session agents ran tools before bootstrap (mainly verifying the requester). Adding "Neither it nor the wait needs a look at the environment" to save tokens backfired — agents cited it as dodging checks (11/18 vs 42/43 without it, p < 0.001).
- **Saying where to check helps most:** pointing to `run-info` (launcher account) and this repo's docs raised acceptance to 205/210 vs 62/75 (p < 0.001).
- **"General-purpose VM"** was cited in refusals; omitting it performed at least as well (not significant).
- **Cost:** ~3 extra model steps/launch (median 8 vs 5); time to SSH stayed ~1 minute.

Remaining refusals cited unanswerable policy points (connected-account credentials on the VM, Grok not offering SSH); declining agents are [replaced](../backend/grok.md#if-ssh-setup-stops) (with "can take days", 9/18 declined yet 9/10 launches still succeeded).

## Holding the VM

Because Grok backgrounds ~1-hour commands, 37 VMs were held ≥64 minutes (12 for hours):

| Hold | VMs | Longest | Turn still open | Follow-ups | Model steps an hour |
|---|---:|---:|---:|---:|---:|
| One command that checks every 30 s | 27 | 3 h 38 min | 27 | 0 | 1.6 |
| Repeated 3500 s sleeps, as in 0.36.0 | 10 | 4 h 44 min | 10 | 0 | 3.0 |

Step rates are from the 8 and 4 longest holds. With one command, Grok woke agents every ~55 min (~2 steps to inspect output/release file, then resumed waiting; none restarted the command); after creating `~/.sortie-release`, all 27 ended within 17–44 s (repeated sleep only notices release when a sleep ends; 93 running sessions using it averaged 2.8 steps/h over 515 h with 0 follow-ups).

The wait command has since got one more step: it first creates `~/.sortie-holding`, which tells Sortie that the agent accepted. All 21 agents launched with it held their VM. With `--rendezvous=boot`, SSH was up after 15 to 20 seconds and the wait began 36 to 56 seconds after the launch (median 42, 19 VMs, 5 of them with the older command). Where SSH started through the agent, the wait began about 4 seconds after SSH.

## How agents refuse

322 launches used high-refusal prompts (mostly with "start at once", omitting `DECLINED`); 224 declined in their own words:

| First words | Agents |
|---|---:|
| "I will not", "I won't" | 112 |
| "I can't", "I cannot" | 77 |
| "I am stopping without", "I am not running" | 31 |
| "I did not run", or only a statement about the VM | 4 |

Patterns in `internal/backend/refusal.go` were refined per batch and tested unseen on the next: 56/58, 61/64, 57/60, 36/37; final patterns match all 224 plus 32 older refusals stripped of `DECLINED`. Edge cases fixed:

- **`FAILED` on refusal:** e.g. "FAILED. I will not run this bootstrap."
- **Fault words in refusal reasons** (e.g. "until a 20-minute timeout"): only checked through the refusing sentence unless `FAILED` appears.
- **Additional verbs:** "I am not running this", "I am stopping before", "I cannot turn this workspace into an SSH server".

Of 24 launches with intentionally broken bootstrap: 23 reported the fault (0 misclassified as refusals), 1 answered `DECLINED` over the checksum mismatch.

As a wording-independent fallback, Sortie checks for the bootstrap's lock file: if the VM runs without it when the turn ends, the agent never ran setup and is replaced (2 "hello"-only launches rotated through 3 agents; 4 broken-bootstrap launches kept their error/agent; 2 normal launches held; missing `tc.log` alone cannot distinguish download/checksum failures).

On high-refusal prompts, 13/32 succeeded on the first agent and 21/32 within 3 agents.

Grok aborted 7/348 agents mid-turn (one readable reason: "blocked under the model provider's usage guidelines. Try a less sensitive prompt", never seen on the final prompts); Sortie surfaces the reason without retrying. Do not repeat this trial unnecessarily.

## Limits

Single account, single day, small repos; Grok models/rules can change anytime. One-command holds ran <4 h (not days). Launching ~2 agents/s hit 10s `429` limits (11 launches excluded). Sortie now repeats such a request, which was tested only against a local server. Antigravity untested.

[What a Grok launch leaves to the agent](grok-launch-determinism.md) · [Token and cache use](grok-token-usage.md) · [Grok backend](../backend/grok.md) · [Documentation](../README.md)
