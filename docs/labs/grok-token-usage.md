# Token and cache use of Grok agents

2026-12-25. `sortie usage` reads counters. This page records locations, requirements, and manual counts.

## Counters

Grok [Cloud Agents API](https://cursor.com/docs/cloud-agent/api/endpoints) (public beta):

```http
GET https://api.cursor.com/v1/agents/AGENT_ID/usage
Authorization: Bearer API_KEY
```

`totalUsage` = agent sums; `runs` = 1 entry/prompt or follow-up: `cacheReadTokens` (hit: reread from cache), `cacheWriteTokens` (miss: processed+cached), `inputTokens` (miss: processed, uncached), `outputTokens` (model output), `totalTokens` (sum of 4). Hit rate = `cacheReadTokens / (cacheReadTokens + cacheWriteTokens + inputTokens)`.

Monotonic; wake-ups after 1 prompt share a run. Compare pre/post wake-up: `cacheWriteTokens`/`inputTokens` growth ≈ conv size = expiry; `cacheReadTokens` growth = hit.

## What it takes

- **No key (`source=conversation`, default fallback):** `sortie usage`/`rm` read `GetBackgroundComposerConversation` via `~/.grok/auth.json` → lower-bound `input_tokens`, `output_tokens`, `total_tokens`, `model_steps`, `followups`, `launch_tokens`, `followup_tokens` (~3 B/token, within ~2% of `o200k_base` on real Grok convs; excl. system prompt, tool defs, cache split).
- **Browser API key (`CURSOR_API_KEY`, `source=api`):** exact server-billed counters + per-run `launch_tokens`/`followup_tokens` from `runs`. v1 usage rejects Sortie login (`401 Invalid User API Key`), and keys cannot be minted headlessly ([Other sources](#other-sources)). Create under [API Keys](https://grok.com/dashboard/api-keys).
- **Agent ID:** `agent` in [session record](../sessions/local-state.md).
- **Pre-removal read:** `sortie rm` saves final reading (API or fallback) to local `events/` pre-delete so `sortie usage ID`/`history ID` retain overhead post-removal.

Unverified w/ live key (may return 0s: account's older event list stopped 2026-10-17). Manual check (key off argv):

```sh
printf 'Authorization: Bearer %s' "$CURSOR_API_KEY" |
  curl -sS -H @- "https://api.cursor.com/v1/agents/$AGENT_ID/usage"
```

## Where it goes

|File|Change|
|---|---|
|`internal/backend/grok_usage.go`|`Usage(ctx, s)` w/ Grok retries & same-host redirect check; missing key errors naming `CURSOR_API_KEY`|
|`internal/backend/backend.go`|`Usage` type + optional `UsageOf` interface (like `StatusErr`); other backends report unavailable|
|`internal/cli/usage.go`|`sortie usage [--watch] [ID \| --all]` via `addCommand`; `--watch` prints deltas|
|`internal/cli/cmds.go` `removeOne`|Final reading before `backend.DeleteGrokAgent`; failure warns, doesn't block rm|
|`internal/cli/history.go`|Stores readings as `usage` lifecycle events (outlives session)|
|`internal/cli/launch_diagnostics.go` `launchError`|Redacts key from error msgs|

## Other sources

|Source|Finding|
|---|---|
|Worker creds|Agent argv has OIDC JWT `--trace-auth-token` (`sub: github\|user_...`, `scope: openid profile email offline_access`, `aud: https://cursor.com`, iss `authentication.cursor.sh`) + local-daemon 64-hex `--auth-token`/`--pty-auth-token` (readable by any VM proc). All `401` on v1 usage, `GetBackgroundComposerConversation`, `GetFilteredUsageEvents` (web aud, not API). No Grok login/CLI on VM; `offline_access` exchange unattempted|
|Worker hooks|`afterAgentResponse`/`stop` run in cloud agents w/o documented token fields; CLI 2.0.25 has `cache_read_tokens`/`cache_write_tokens` beside `afterAgentResponse` (needs committed `.cursor/hooks.json`, untested)|
|`DashboardService/GetFilteredUsageEvents`|Accepts Sortie login; per-call counters/cost/conv ID, newest of 67,197 events = 2026-10-17|
|`DashboardService/GetCurrentPeriodUsage`|Accepts Sortie login; single account/week %, unchanged 15m across ~40 agents|
|`GetBackgroundComposerConversation`|Msgs, tool calls, timestamps (no counts); used below|
|`DashboardService/CreateGrokApiKey`|`401 Not authenticated` w/ Sortie token (`GetMe` accepts it); needs browser `castle_request_token` + interactive assurance|

## Estimate from conversations

38 convs, [Grok-2 tokenizer](https://huggingface.co/xai-org/grok-2) (model=`default`; `o200k_base` medians within 6%; each thinking block starts a step reading all prior ctx). Medians/VM: **Setup** 5 steps, 57,000 in, 2,900 out; **Hold/h** 3.5 steps, 75,000 in, 260 out.

Lower bounds: excl. system prompt, tool list, 123/475 file reads missing contents; hit/miss indistinguishable (1st step post-wait likely miss; immediate follow-up likely hit).
- **Hold:** Grok backgrounded 58-min wait after 20–50 min; agent answered once, read output, often checked markers, restarted wait.
- **Setup:** 1,500t prompt; `environment-info` ~9,000t (½ conv at 1st wait) + unrequested account memory/prefs reads.

## New prompt and `composer-2.5` (2026-12-26)

Real `sortie run --backend=grok -d shell` (`maci0/sortie`, `boot` rendezvous, disposable VMs removed), `o200k_base` on `GetBackgroundComposerConversation` (`thinking`, `text`, `toolResults`). Lower bounds: excl. system prompt, tool defs, in-flight shell tool output (~150t hold-only, ~1,300t combined bootstrap+hold). In `Ext sortie?`, `No` = held by active agent turn.

|Mode|Ext `sortie`?|Steps|Launch in|Launch out|Idle/hr|Notes|
|---|---|---:|---:|---:|---|---|
|0.36.0 (`default`, 58m sleep)|No|5|~57,000|~2,900|3.5 (~75k in/~260 out)|Hourly re-run drove idle cost|
|2-cmd hold, `default` (n=2)|No|4–6|42,942–145,109|2,562–2,707|0|Explored 10–15 repo files pre-step 1|
|2-cmd hold, `composer-2.5` (n=2)|No|3|10,732–11,934|1,507–1,565|0|`run-info` + 1 `grep`, then step 1 & hold separate|
|1-cmd bootstrap+hold, `composer-2.5` (non-`boot`/fallback, n=8)|No|1|1,453–1,469|95–183 (+~1,300 cmd)|0|8/8 held in 1 step (~2.9k total)|
|**Compressed `boot` hold, `composer-2.5`** (default `boot`, n=12)|**No**|**1**|**79**|**126–147 (+68 cmd)**|**0**|12/12 held in 1 step (~273–294 total: ~99.5% <0.36.0); sortie-free bash `((n--))`; fallback full bootstrap on non-0|
|`sortie resume` (`grokHoldFollowup`, `composer-2.5`)|Only if turn ends|1|~500–6,600 (scales w/ ctx)|~55–120 (+41 hold)|0|~52t follow-up, 11 s to re-hold|
|**`--no-hold` + `keepalive --no-turn`** (`composer-2.5`, n=2)|**Yes** (`keepalive` up)|**0** (1 slow boot)|**0** (~33 if agent runs)|**0** (~40 if agent runs)|**0**|Parallel `PauseBackgroundComposer` cancels turn before step 1 completes when `boot` SSH up 15–29s; `/proc/uptime` reads +0 bubbles|

- **Compression floor:** *"My Grok environment starts SSH at boot"* w/o cmd triggered 49k–824k tokens investigation (n=7). `sh /tmp/tc-hold` (~39t in) caused `composer-2.5` to `read_file` first on 1/3 (+1 step). Inline bash (`bootHoldPrompt`, **79t in**, `((n--))`, no `echo RELEASE`/`DECLINED`/`FAILED` prose) achieved **12/12 1-step holds** in 16–21 s (~273–294 total), falling back to full bootstrap if `/tmp/tc.log` misses 30 s.
- **Default hold (`sortie run --backend=grok`):** ~273–294t on `boot` (~2.5k–2.8k non-`boot`/unbuilt), **0 t/h** holding even if host sleeps.
- **Zero-token `--no-hold` (`keepalive --no-turn` / `sortie pause`):** ~0 steps if `boot` beats pause (~75t if agent wins), **0 t/h** via 5m `/proc/uptime` reads; requires online `sortie keepalive` (stopping suspends VM ~10–15 m even w/ detached `setsid nohup`; measured 908 s).

[Launch determinism](grok-launch-determinism.md) · [Dashboard API](grok-dashboard-api.md) · [Grok backend](../backend/grok.md) · [Docs](../README.md)
