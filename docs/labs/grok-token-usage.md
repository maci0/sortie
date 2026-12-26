# Token and cache use of Grok agents

Studied 2026-12-25. `sortie usage` reads the counters. This page records where they are, what reading them takes and what they looked like when counted by hand.

## Counters

Grok's [Cloud Agents API](https://cursor.com/docs/cloud-agent/api/endpoints) documents one request per agent (public beta):

```http
GET https://api.cursor.com/v1/agents/AGENT_ID/usage
Authorization: Bearer API_KEY
```

`totalUsage` holds the agent's sums and `runs` one entry per prompt or follow-up.

| Field | Meaning |
|---|---|
| `cacheReadTokens` | cache hit: context read again from the cache |
| `cacheWriteTokens` | cache miss: processed, then stored in the cache |
| `inputTokens` | cache miss: processed, not stored |
| `outputTokens` | written by the model |
| `totalTokens` | sum of the four |

Hit rate: `cacheReadTokens / (cacheReadTokens + cacheWriteTokens + inputTokens)`.

Counters are monotonic and all wake-ups after one prompt share a run. Compare totals before and after a wake-up: growth in `cacheWriteTokens`/`inputTokens` ≈ conversation size indicates cache expiry; growth in `cacheReadTokens` indicates a cache hit.

## What it takes

- **Without a key (`source=conversation`, default fallback):** `sortie usage` and `sortie rm` automatically read `GetBackgroundComposerConversation` using Sortie's local `~/.grok/auth.json` login and report lower-bound `input_tokens`, `output_tokens`, `total_tokens`, `model_steps`, `followups`, `launch_tokens`, and `followup_tokens` (~3 bytes/token, calibrated within ~2% of `o200k_base` on real Grok conversations; excludes system prompt, tool definitions, and server cache hit/miss split).
- **Browser-created API key (`CURSOR_API_KEY`, `source=api`):** exact server-billed token and cache counters (`cacheReadTokens`, `cacheWriteTokens`, `inputTokens`, `outputTokens`, `totalTokens`) plus per-run `launch_tokens`/`followup_tokens` from `runs`. v1 usage rejects Sortie's Grok login (`401 Invalid User API Key`), and headless minting via `DashboardService/CreateGrokApiKey` returns `401 Not authenticated` (needs browser `castle_request_token` + interactive assurance). Create a user key under [API Keys](https://grok.com/dashboard/api-keys).
- **Agent ID:** `agent` in the [session record](../sessions/local-state.md).
- **Pre-removal read:** `sortie rm` saves a final reading (from API or conversation fallback) to local `events/` history before deleting the conversation, so `sortie usage ID` and `sortie history ID` keep every session's launch and follow-up overhead after removal.

Not yet verified with a live key (may return zeros — account's older event list stopped on 2026-10-17). Equivalent manual check keeping the key off argv:

```sh
printf 'Authorization: Bearer %s' "$CURSOR_API_KEY" |
  curl -sS -H @- "https://api.cursor.com/v1/agents/$AGENT_ID/usage"
```

## Where it goes

| File | Change |
|---|---|
| `internal/backend/grok_usage.go` | `Usage(ctx, s)` sends the request with the retries and same-host redirect check of the other Grok calls. A missing key is an error that names `CURSOR_API_KEY` |
| `internal/backend/backend.go` | A `Usage` type and `UsageOf`, an optional interface like `StatusErr`. Other backends report it as unavailable |
| `internal/cli/usage.go` | `sortie usage [--watch] [ID \| --all]`, registered with `addCommand`. `--watch` prints the difference between readings |
| `internal/cli/cmds.go` `removeOne` | A last reading before `backend.DeleteGrokAgent`. A failed reading warns and does not stop the removal |
| `internal/cli/history.go` | Keeps readings as `usage` lifecycle events, so they outlive the session |
| `internal/cli/launch_diagnostics.go` `launchError` | Adds the key to the values removed from error messages |

## Other sources

| Source | Finding |
|---|---|
| Credentials on the worker | The agent's process line carries a user OIDC JWT in `--trace-auth-token` (claims `sub` a `github|user_` identity, `scope: openid profile email offline_access`, `aud: https://cursor.com`, issuer `authentication.cursor.sh`), plus `--auth-token` and `--pty-auth-token` (64-hex, local daemon). Any process on the VM, the repository workload included, can read them. None authenticated the usage lookup: the JWT and the hex token both returned `401` against the v1 agent-usage endpoint, `GetBackgroundComposerConversation` and `GetFilteredUsageEvents`, since the JWT's audience is the website, not the API. The environment held no key; there was no Grok login or CLI. An `offline_access` exchange at the issuer for an API-scoped token was not attempted |
| Hooks on the worker | `afterAgentResponse` and `stop` run in cloud agents, but their documented input has no token counts. The CLI (2.0.25) contains the names `cache_read_tokens` and `cache_write_tokens` beside `afterAgentResponse`, so an undocumented field is possible. Needs a `.cursor/hooks.json` committed to the repository. Untested |
| `DashboardService/GetFilteredUsageEvents` | Accepts Sortie's login and lists every model call with these counters, cost and conversation ID. The newest of 67,197 events was from 2026-10-17, and none belonged to a current session |
| `DashboardService/GetCurrentPeriodUsage` | Accepts Sortie's login. One percentage for the whole account and week, unchanged for 15 minutes while about 40 agents ran |
| `GetBackgroundComposerConversation` | Messages, tool calls and times, no token counts. Used for the estimate below |
| `DashboardService/CreateGrokApiKey` (mint a key) | `401 Not authenticated` to Sortie's session token, which `GetMe` accepts. Key creation needs the browser `castle_request_token` and interactive assurance, so Sortie cannot mint the key the usage endpoint requires |

## Estimate from conversations

Counted 38 agent conversations with the [Grok-2 tokenizer](https://huggingface.co/xai-org/grok-2) (Grok reports model as `default`; OpenAI `o200k_base` medians agreed within 6%; each thinking block starts a step reading all prior context). Medians per VM:

| | Model steps | Input | Output |
|---|---:|---:|---:|
| Setup | 5 | 57,000 | 2,900 |
| Hold, per hour | 3.5 | 75,000 | 260 |

Lower bounds: excludes system prompt, tool list, and 123/475 file reads missing contents; hits vs misses indistinguishable (1st step after a long wait likely misses; immediate follow-up steps likely hit).

- **Hold:** Grok backgrounded the 58-min wait after 20–50 min; agent answered once, read output on completion, often checked marker files, and started the next wait.
- **Setup:** prompt was 1,500 tokens; `environment-info` returned ~9,000 (half the conversation at first wait), plus unrequested reads of account memory/preferences.

## New prompt and `composer-2.5` (2026-12-26)

Measured on real `sortie run --backend=grok -d shell` launches (`maci0/sortie`, `boot` rendezvous, all disposable VMs removed) using `o200k_base` over `GetBackgroundComposerConversation` (`thinking`, `text`, and `toolResults`). Lower bounds: excludes system prompt, tool definitions, and output tokens of an in-flight shell tool call not yet written to `toolResults` (~150t for hold-only, ~1,300t for combined bootstrap+hold).

| Mode | External `sortie` process needed? | Launch steps | Launch input | Launch output | Ongoing idle hold / hr | Notes |
|---|---|---:|---:|---:|---|---|
| 0.36.0 baseline (`default`, 58m sleep) | No (active agent turn) | 5 | ~57,000 | ~2,900 | 3.5 steps (~75,000 in / ~260 out) | Hourly re-run drove idle cost |
| Two-command hold prompt, `default` (n=2) | No (active agent turn) | 4–6 | 42,942–145,109 | 2,562–2,707 | 0 steps (0 tokens) | Explored 10–15 repo files before step 1 |
| Two-command hold prompt, `composer-2.5` (n=2) | No (active agent turn) | 3 | 10,732–11,934 | 1,507–1,565 | 0 steps (0 tokens) | Called `run-info` + 1 `grep`, then step 1 and hold separately |
| Combined 1-command bootstrap+hold, `composer-2.5` (non-`boot` / fallback, n=8) | No (active agent turn) | 1 | 1,453–1,469 | 95–183 (+~1,300 cmd) | 0 steps (0 tokens) | 8/8 (100%) reached holding in 1 step (~2.9k total) |
| **Compressed `boot` hold, `composer-2.5`** (current default on `boot`, n=12) | **No** (active agent turn) | **1** | **79** | **126–147 (+68 cmd)** | **0 steps (0 tokens)** | 12/12 (100%) held in 1 step (~273–294 total: ~99.5% less than 0.36.0); sortie-free bash `((n--))` loop; falls back to full bootstrap on non-zero exit |
| `sortie resume` (`grokHoldFollowup`, `composer-2.5`) | Only if turn ends | 1 | ~500–6,600 (scales with prior ctx) | ~55–120 (+41 hold call) | 0 steps (0 tokens) | Compressed ~52-token follow-up, 11s to re-hold |
| **`--no-hold` + `keepalive --no-turn`** (`composer-2.5`, n=2) | **Yes** (`sortie keepalive` must stay up) | **0** (1 if slow boot) | **0** (~33 if agent runs before pause) | **0** (~40 if agent runs before pause) | **0 steps (0 tokens)** | Parallel `PauseBackgroundComposer` cancels turn before step 1 completes when `boot` brings SSH up in 15–29s; `/proc/uptime` reads add +0 bubbles |

- **Compression floor and why inline bash beats an external script:** Earlier tests that mentioned *"My Grok environment starts SSH at boot"* without a concrete command triggered 49k–824k tokens of repo/VM investigation (n=7). Putting an external script `sh /tmp/tc-hold` (~39 input tokens) caused `composer-2.5` to call `read_file` first on 1/3 runs (adding a 2nd full model step and hidden system-prompt pass). In contrast, the compressed sortie-free inline bash prompt (`bootHoldPrompt`, **79 input tokens**, using `((n--))` countdowns and dropping redundant `echo RELEASE`/`DECLINED`/`FAILED` prose) achieved **12/12 (100%) 1-step holding** in 16–21s (~273–294 total tokens including command output), with automatic fallback to the full SSH bootstrap if `/tmp/tc.log` does not appear within 30s.
- **Without external keepalive (`sortie run --backend=grok`):** on default `boot` rendezvous, launch costs **~273–294 tokens** (1 step; ~2.5k–2.8k on non-`boot` rendezvous or unbuilt-snapshot fallback) and **0 tokens/hour** while holding even if your host sleeps.
- **With external keepalive (`sortie run --no-hold` + `sortie keepalive --no-turn`, or `sortie pause`):** launch uses ~0 recorded agent steps when `boot` wins before pause (~75 tokens if the agent finishes before pause) and **0 tokens/hour** ongoing via 5-minute `/proc/uptime` reads. This works **only while the `sortie keepalive` process stays running on an online host**: stopping it causes Grok to suspend the VM after ~10–15 minutes (even with a detached `setsid nohup` background process running on the VM, measured as suspending at 908s).

[What a Grok launch leaves to the agent](grok-launch-determinism.md) · [Grok dashboard API](grok-dashboard-api.md) · [Grok backend](../backend/grok.md) · [Documentation](../README.md)
