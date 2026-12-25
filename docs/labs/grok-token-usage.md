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

The counters only grow, and every wake-up after one prompt belongs to the same run. To see whether one wake-up hit the cache, read the totals before and after it. If `cacheWriteTokens` or `inputTokens` grew by about the size of the conversation, the cache had expired. If `cacheReadTokens` did, it was a hit.

## What it takes

- **An API key, created in the browser.** The v1 usage endpoint rejected Sortie's Grok login with `401 Invalid User API Key`. Minting a key headlessly is blocked: `DashboardService/CreateGrokApiKey` on `api2.cursor.sh` returned `401 Not authenticated` to the same session token that `GetMe` accepts, because key creation wants the browser's `castle_request_token` and an interactive-session assurance the stored JWT lacks. Create a user key under [API Keys](https://grok.com/dashboard/api-keys) and export it as `CURSOR_API_KEY`.
- **The agent ID.** `agent` in the [session record](../sessions/local-state.md).
- **A reading before removal.** `sortie rm` deletes the conversation; it saves a last reading to local history first when a key is set.

Check one agent first. The endpoint has not been read with a valid key here. It may report zeros, as the account's older event list ended on 2026-10-17 (below). `sortie usage ID` sends the same request. This keeps the key out of the process table:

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

The conversations of 38 agents were counted with the published [Grok-2 tokenizer](https://huggingface.co/xai-org/grok-2). Grok reports the model only as `default`. OpenAI's `o200k_base` gave medians within 6%. A thinking block counts as the start of a model step, and each step reads everything before it. Medians per VM:

| | Model steps | Input | Output |
|---|---:|---:|---:|
| Setup | 5 | 57,000 | 2,900 |
| Hold, per hour | 3.5 | 75,000 | 260 |

These are lower bounds. Grok's system prompt and tool list are not in the conversation, and 123 of 475 file reads lacked their contents. Hits and misses cannot be told apart. The first step after a long wait probably misses, the steps seconds after it probably hit.

- **Hold.** Grok moved the 58-minute wait to the background after 20 to 50 minutes. The agent then answered once, opened the output file when the wait ended, often checked Sortie's marker files and started the next wait.
- **Setup.** The prompt was 1,500 tokens. Grok's `environment-info` tool returned about 9,000, half of the conversation at the first wait. Agents also read the account's memory and preference files. The prompt asks for none of that.

[What a Grok launch leaves to the agent](grok-launch-determinism.md) · [Grok dashboard API](grok-dashboard-api.md) · [Grok backend](../backend/grok.md) · [Documentation](../README.md)
