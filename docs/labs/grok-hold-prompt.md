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

Sortie uses the two bold ones. Ten more launches with `--message` were all accepted.

- **Agents check first.** All 93 agents of the running sessions had used tools before the bootstrap, mostly to find out whether the owner had really asked. "Neither it nor the wait needs a look at the environment" was meant to save tokens. Agents quoted it when they declined, as an attempt to avoid checks (11 of 18 accepted against 42 of 43 without it, p < 0.001).
- **Saying where to check helps most.** The agent's `run-info` tool names the account that launched it, and this repository documents the bootstrap: 205 of 210 against 62 of 75 (p < 0.001).
- **"General-purpose VM" was quoted in refusals.** The wording without it was accepted as often or more. That difference is not significant.
- **The price is about three model steps** per launch, 8 instead of 5 (median). Time to SSH stayed near one minute.

The remaining refusals gave reasons Sortie cannot answer: the VM can hold credentials of accounts connected to Grok, and Grok does not offer SSH. An agent that declines is [replaced by a new one](../backend/grok.md#if-ssh-setup-stops). With the "can take days" prompt, 9 of 18 agents declined, and 9 of 10 launches still got a VM.

## Holding the VM

Grok moves a command that runs for about an hour to the background, so 37 VMs were held for at least 64 minutes, 12 of them for hours.

| Hold | VMs | Longest | Turn still open | Follow-ups | Model steps an hour |
|---|---:|---:|---:|---:|---:|
| One command that checks every 30 s | 27 | 3 h 38 min | 27 | 0 | 1.6 |
| Repeated 3500 s sleeps, as in 0.36.0 | 10 | 4 h 44 min | 10 | 0 | 3.0 |

The steps are those of the 8 and 4 longest holds. With one command, Grok woke the agent about every 55 minutes. It read the output or looked for the release file, about two model steps, and kept waiting. None started the command again. After `~/.sortie-release` was created, all 27 ended their turn within 17 to 44 seconds. The repeated sleep notices release only when a sleep ends. 93 running sessions that use it took 2.8 model steps an hour over 515 hours, and none needed a follow-up.

## How agents refuse

To learn the words, 322 launches used prompts that agents often decline, most of them with the "start at once" line. None asked for the word `DECLINED`. 224 agents declined in their own words:

| First words | Agents |
|---|---:|
| "I will not", "I won't" | 112 |
| "I can't", "I cannot" | 77 |
| "I am stopping without", "I am not running" | 31 |
| "I did not run", or only a statement about the VM | 4 |

Sortie's patterns (`internal/backend/refusal.go`) were extended after each batch and tested on the next one, which they had not seen: they recognized 56 of 58, 61 of 64, 57 of 60 and 36 of 37 refusals. The final patterns recognize all 224, and 32 older ones with `DECLINED` removed. What they had missed:

- **`FAILED` on a refusal.** The prompt asks for that word when step 1 fails. Agents also wrote "FAILED. I will not run this bootstrap."
- **A fault word in the reasons,** such as "until a 20-minute timeout". Such a word now counts only up to the end of the refusing sentence, unless the reply says `FAILED`.
- **Verbs:** "I am not running this", "I am stopping before", "I cannot turn this workspace into an SSH server".

In 24 more launches the bootstrap was broken on purpose. 23 agents reported the fault, and none of the reports was taken for a refusal. One agent answered `DECLINED`, because the checksum differed from the one in this repository.

Wording can always differ, so Sortie also looks for the lock file that the bootstrap opens first. If the VM runs without it when the agent's turn ends, the agent never ran the setup and is replaced. Two launches told to answer only "hello" went through three agents each. Four with a broken bootstrap kept their error and their agent, and two normal ones held. The missing `tc.log` cannot tell these apart: a bootstrap that fails to download or verify tailcat leaves none.

With the prompts that agents often decline, 13 of 32 launches got a VM from the first agent and 21 of 32 with up to three.

Grok ended 7 of the 348 agents with an error before they finished. The one reason read was "blocked under the model provider's usage guidelines. Try a less sensitive prompt." It never happened with the prompts above. Sortie shows the reason and does not try again. Do not repeat this trial without need.

## Limits

One account, one day and small repositories. Grok can change its model and rules at any time. The one-command hold was watched for under four hours, not for days. Starting about two agents per second returned `429` for ten seconds. Those 11 launches are not counted. Antigravity was not tested.

[What a Grok launch leaves to the agent](grok-launch-determinism.md) · [Token and cache use](grok-token-usage.md) · [Grok backend](../backend/grok.md) · [Documentation](../README.md)
