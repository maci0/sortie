# Launch prompts for Grok agents

2026-12-25, Sortie 0.36.0, `--rendezvous=tailcat`. [Launch prompt](../project/architecture.md#cloud-agents) asks agent to start SSH + hold VM. 11 wordings compared in 465 disposable shell launches (mixed blocks); all kept `DECLINED` offer & true claims.

## Accepting the launch

Launches reaching SSH (neutral repos don't mention Sortie; `guild-rebrew` does & its Grok env has Sortie tools):

|Prompt|Neutral|`guild-rebrew`|
|---|---:|---:|
|Release 0.36.0|37/45|8/9|
|1 wait cmd instead of repeated sleeps|13/15|9/9|
|1 cmd + why wait needed|12/15|9/9|
|"Start at once", no env look needed|not run|5/9|
|Same + 1 cmd that "can take days"|not run|6/9|
|0.36.0 + where to check owner|44/45|8/8|
|1 cmd, why, + where to check owner|43/45|8/8|
|**Same, "to work on this VM from my own machine"**|**89/90**|not run|
|0.36.0 w/ both changes|29/30|not run|
|"to run my code-review tool, gauntlet, on this VM"|60/70|not run|
|**"to work on this VM …, to run gauntlet, my code-review tool"**|**49/49**|not run|

Sortie uses bold prompts. 10/10 extra `--message` launches accepted.
- **Agents check first:** 93/93 running agents ran tools pre-bootstrap (verifying requester). Adding "Neither it nor the wait needs a look at the environment" backfired (cited as dodging checks: 11/18 vs 42/43, p < 0.001).
- **Where to check helps most:** pointing to `run-info` (launcher account) + repo docs raised acceptance 205/210 vs 62/75 (p < 0.001).
- **"General-purpose VM"** cited in refusals; omitting was ≥ as good (n.s.).
- **Cost:** ~3 extra steps/launch (median 8 vs 5); time to SSH ~1 min.
- Remaining refusals cited unanswerable policy points (connected-account creds on VM, Grok not offering SSH); declining agents [replaced](../backend/grok.md#if-ssh-setup-stops) ("can take days": 9/18 declined, 9/10 launches succeeded).

## Holding the VM

Grok backgrounds ~1 h cmds; 37 VMs held ≥64 m (12 for hours):

|Hold|VMs|Longest|Turn still open|Follow-ups|Steps/h|
|---|---:|---:|---:|---:|---:|
|1 cmd checking /30 s|27|3h 38m|27|0|1.6|
|Repeated 3500 s sleeps (0.36.0)|10|4h 44m|10|0|3.0|

Rates from 8 & 4 longest holds. 1 cmd: Grok woke agents every ~55 min (~2 steps inspect output/release file, resumed; none restarted); creating `~/.sortie-release` ended 27/27 in 17–44 s (repeated sleep waits for sleep end; 93 running sessions avg 2.8 steps/h over 515 h, 0 follow-ups).

Updated wait creates `~/.sortie-holding` first (signals acceptance): 21/21 held. `--rendezvous=boot`: SSH 15–20 s, wait began 36–56 s (median 42, 19 VMs, 5 older cmd). Agent-started SSH: wait began ~4 s post-SSH.

## How agents refuse

322 high-refusal launches (mostly "start at once", no `DECLINED`); 224 declined in own words: "I will not"/"I won't" 112, "I can't"/"I cannot" 77, "I am stopping without"/"I am not running" 31, "I did not run"/VM statement only 4.

`internal/backend/refusal.go` patterns refined per batch, tested unseen: 56/58, 61/64, 57/60, 36/37; final matches all 224 + 32 older `DECLINED`-stripped refusals. Edge cases fixed:
- `FAILED` on refusal (e.g. "FAILED. I will not run this bootstrap.").
- Fault words in refusal reasons (e.g. "until a 20-minute timeout"): checked only through refusing sentence unless `FAILED` appears.
- Extra verbs: "I am not running this", "I am stopping before", "I cannot turn this workspace into an SSH server".

24 broken-bootstrap launches: 23 reported fault (0 misclassified), 1 `DECLINED` on checksum mismatch.

Wording-independent fallback: check bootstrap lock file; if missing when turn ends on running VM, agent never ran setup → replaced (2 "hello"-only rotated 3 agents; 4 broken-bootstrap kept error/agent; 2 normal held; missing `tc.log` alone can't distinguish download/checksum failures). High-refusal prompts: 13/32 succeeded 1st agent, 21/32 ≤3 agents. Grok aborted 7/348 mid-turn (1 readable reason: "blocked under the model provider's usage guidelines. Try a less sensitive prompt"; unseen on final prompts), surfaced w/o retry. Don't repeat this trial unnecessarily.

## Limits

1 account, 1 day, small repos; Grok models/rules change anytime. 1-cmd holds <4 h (not days). ~2 agents/s hit 10 s `429` (11 excluded); Sortie now retries (tested locally only). Antigravity untested.

[Launch determinism](grok-launch-determinism.md) · [Token & cache](grok-token-usage.md) · [Grok backend](../backend/grok.md) · [Docs](../README.md)
