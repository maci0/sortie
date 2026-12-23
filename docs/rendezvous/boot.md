# boot rendezvous

The repository's Grok environment starts the SSH server when the VM boots, before the agent acts. The address then arrives as with [tailcat](tailcat.md).

```sh
sortie run --backend=grok --rendezvous=boot -d shell
```

The first launch writes a `sortie-tailcat-HASH` terminal to your personal Grok environment for the repository. Grok runs terminals only beside a `start` command, so Sortie adds a harmless one if you have none, and any terminals of your own that were idle without it then run too. Grok builds a snapshot after each change, about three minutes. Until then, and whenever the boot step fails, SSH starts through the agent as with `tailcat`. Later launches skip that wait.

## Bootstrap

The terminal's command holds your SSH public key, a random seed, a date and the ordinary bootstrap. It is the same for every launch with the same key and Sortie bootstrap. Each VM derives a topic from the seed and its own agent ID, which Sortie chooses before launch. From the topic, both sides compute the keys and address of a gate: a tailcat server on the VM that accepts one line, the address of Sortie's listener. Sortie dials the gate from before the launch until it answers. Then the VM starts SSH and reports to that listener. A VM nobody dialled within a minute exits without starting SSH, so Grok agents you start elsewhere stay closed.

The agent receives the `tailcat` prompt with one added sentence: the environment may have started this server at boot, and the command then reuses it. The bootstrap reuses the running server, and the agent still holds the VM.

Each SSH key and bootstrap version has its own terminal and seed, so several computers can share the environment. A VM runs every terminal, and only the announced one starts SSH. Launches with another rendezvous leave them alone. The first launch with a new key or bootstrap version uses its agent until the next build.

The command also holds a date. A `boot` launch renews its own after 30 days, keeping the seed. Later Grok launches on the repository remove terminals not renewed for 90 days.

## If the agent declines

SSH can be in use before the agent answers. If it declines to hold the VM, Sortie does not ask again. `status`, `wait` and an attached session warn that Grok can recycle the VM within minutes. Copy your work off it.

## Remove it

```sh
sortie system prune-boot
sortie system prune-boot --yes
```

Run it in a checkout of the repository. The first command lists the terminals, the second removes them, those of your other keys and computers included, and Sortie's `start` command. New VMs use the change after the next build. The next `boot` launch installs its terminal again.

## Pros

- SSH does not wait for the agent. [Eleven trials](../labs/grok-launch-determinism.md#boot-configuration) were ready in 19 to 25 s, against a median of 43 s.
- No change per launch, so overlapping launches, `--replicas` and launches with another rendezvous do not disturb each other.

## Cons

- Grok only, and it relies on undocumented behavior: the agent ID file on the VM and the environment API.
- Every VM of the repository runs each terminal, which opens its gate for a minute and exits unless announced. The gate uses the New York relay.
- SSH opens before the agent can decline.
- Your public key and the seed are stored with Grok. Someone with the seed and an agent ID can compute that agent's gate keys. Posing as the gate, they learn the listener's address and can report a false one, as with a leaked prompt.
- Like `tailcat`, the listener ends with the launch.
