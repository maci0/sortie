# boot rendezvous

The repository's Grok environment starts the SSH server when the VM boots, before the agent acts. The address then arrives through [ntfy](ntfy.md).

```sh
sortie run --backend=grok --rendezvous=boot -d shell
```

The first launch writes a `sortie-tailcat-HASH` terminal to your personal Grok environment for the repository. Grok runs terminals only beside a `start` command, so Sortie adds a harmless one if you have none, and any terminals of your own that were idle without it then run too. Grok builds a snapshot after each change, about three minutes. Until then, and whenever the boot step fails, SSH starts through the agent as with `ntfy`. Later launches skip that wait.

## Bootstrap

The terminal's command holds your SSH public key, a random seed and the ordinary bootstrap. It is the same for every launch with the same key and Sortie bootstrap. Each VM derives its topic from the seed and its own agent ID, which Sortie chooses before launch. Sortie posts `sortie-wanted` to that topic first. A VM that finds no such message exits without starting SSH, so Grok agents you start elsewhere stay closed.

The agent receives the `ntfy` prompt with one added sentence: the environment may have started this server at boot, and the command then reuses it. The bootstrap reuses the running server, and the agent still holds the VM.

Each SSH key and bootstrap version has its own terminal and seed, so several computers can share the environment. A VM runs every terminal, and only the announced one starts SSH. Sortie keeps the four newest and drops the oldest. The first launch with a new key uses its agent until the next build.

## If the agent declines

SSH can be in use before the agent answers. If it declines to hold the VM, Sortie does not ask again. `status`, `wait` and an attached session warn that Grok can recycle the VM within minutes. Copy your work off it.

## Remove it

Launch once on the repository with another Grok rendezvous. Sortie then removes every `sortie-tailcat` terminal, those of your other computers included, even with other launches pending. A Sortie version without `boot` does not remove them. They stay closed. Deleting them in the Grok dashboard also works. New VMs use the change after the next build.

## Pros

- SSH does not wait for the agent. [Nine trials](../labs/grok-launch-determinism.md#boot-configuration) were ready in 19 to 25 s, against a median of 43 s.
- No change per launch, so overlapping launches and `--replicas` share the terminal.

## Cons

- Grok only, and it relies on undocumented behavior: the agent ID file on the VM and the environment API.
- Mixing modes costs builds: after a launch with another rendezvous, the next `boot` launch writes its terminal again and uses its agent until the build finishes.
- With more than four keys or versions in use, launches evict each other's terminals.
- SSH opens before the agent can decline.
- Your public key and the seed are stored with Grok. Someone with the seed and an agent ID can compute that agent's topic and post a false address, as with a leaked `ntfy` topic.
- `ntfy` trust and limits apply.
