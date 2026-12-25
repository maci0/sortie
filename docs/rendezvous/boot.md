# boot rendezvous

The repository's Grok environment starts the SSH server when the VM boots, before the agent acts. The address then arrives as with [tailcat](tailcat.md).

```sh
sortie run --backend=grok -d shell
```

This channel is the default on Grok. `--rendezvous=tailcat` leaves SSH to the agent.

The first launch writes a `sortie-tailcat-HASH` terminal to your personal Grok environment for the repo. Because Grok runs terminals only beside a `start` command, Sortie adds a harmless one if absent (so any previously idle terminals of yours now run too). Grok builds a snapshot after each change (~3 minutes); until then, and whenever boot fails, SSH starts via the agent like `tailcat`. Later launches skip that wait.

## Bootstrap

The terminal command embeds your SSH public key, a random seed, a date, and the standard bootstrap — identical across launches sharing that key and bootstrap version. Each VM derives a topic from the seed and its pre-chosen agent ID, then waits ≤2 minutes for `/tmp/TOPIC.listener` (written by Sortie via [Grok's API](../labs/grok-sidebar-api.md#vm-files) until consumed) containing Sortie's listener address, before starting SSH and reporting. VMs without the file never start SSH, keeping unrelated Grok agents closed.

The agent gets the `tailcat` prompt plus one sentence noting boot may have started the server; the bootstrap reuses it, and the agent still holds the VM.

Each SSH key + bootstrap version gets its own terminal and seed, letting multiple machines share the environment. VMs run every terminal, but only the announced one starts SSH. Other rendezvous modes leave them untouched; a new key or bootstrap version uses the agent until the next build.

`boot` launches renew their terminal's date after 30 days (keeping the seed); later Grok launches on the repo prune terminals unrenewed for 90 days.

## If the agent declines

SSH is up before the agent answers. A launch that runs something of yours, a profile or a `--setup` script, therefore connects, copies `--upload` files and then waits until the agent holds the VM, which took 38 to 56 seconds from the launch in most trials. If the agent declines, Sortie [starts another one](../backend/grok.md#if-ssh-setup-stops), and nothing of yours has run yet. An agent still undecided after three minutes does not stop the launch, and Sortie says so. With `--message` it does not wait.

A plain `shell` launch does not wait. If its agent declines later, Sortie keeps that VM and does not ask the agent again. `status`, `wait`, `keepalive` and an attached session warn that Grok can recycle the VM within minutes. Copy your work off it. Nothing watches a detached shell, so run `sortie status ID` about three minutes after launching one that must keep running. None of [40 agents](../labs/grok-sidebar-api.md#trials) declined; one instructed to decline did so after ~90s.

## Remove it

```sh
sortie system prune-boot
sortie system prune-boot --yes
```

Run from a repo checkout. The first lists terminals; `--yes` removes all of them (including other keys/machines) and Sortie's `start` command. New VMs reflect the change after the next build; the next `boot` launch reinstalls its terminal.

## Pros

- SSH does not wait for the agent: [40 VMs](../labs/grok-sidebar-api.md#trials) ready in 14–21s vs 36–109s for 5 via the agent.
- No per-launch environment edits, so concurrent launches, `--replicas`, and other rendezvous modes do not interfere.

## Cons

- Grok only; relies on undocumented agent ID file, environment API, and file API (falls back to agent SSH on failure).
- Every repo VM runs every terminal, polling 2 minutes for its file.
- SSH opens before the agent can decline, so a `shell` whose agent declines later is not replaced, and other launches wait for the agent before their work starts.
- Your public key and seed are stored with Grok; the listener-address file stays readable by VM processes (like the prompt).
