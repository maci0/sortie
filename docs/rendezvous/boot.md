# boot rendezvous

The repository's Grok environment starts the SSH server when the VM boots, before the agent acts. The address then arrives as with [tailcat](tailcat.md).

```sh
sortie run --backend=grok -d shell
```

This channel is the default on Grok. `--rendezvous=tailcat` leaves SSH to the agent.

The first launch writes a `sortie-tailcat-HASH` terminal to your personal Grok environment for the repository. Grok runs terminals only beside a `start` command, so Sortie adds a harmless one if you have none, and any terminals of your own that were idle without it then run too. Grok builds a snapshot after each change, about three minutes. Until then, and whenever the boot step fails, SSH starts through the agent as with `tailcat`. Later launches skip that wait.

## Bootstrap

The terminal's command holds your SSH public key, a random seed, a date and the ordinary bootstrap. It is the same for every launch with the same key and Sortie bootstrap. Each VM derives a topic from the seed and its own agent ID, which Sortie chooses before launch. The VM waits up to two minutes for the file `/tmp/TOPIC.listener`, which holds the address of Sortie's listener. Sortie writes it through [Grok's API](../labs/grok-sidebar-api.md#vm-files), trying from the launch until the VM takes it. Then the VM starts SSH and reports to that listener. A VM without the file starts no SSH, so Grok agents you start elsewhere stay closed.

The agent receives the `tailcat` prompt with one added sentence: the environment may have started this server at boot, and the command then reuses it. The bootstrap reuses the running server, and the agent still holds the VM.

Each SSH key and bootstrap version has its own terminal and seed, so several computers can share the environment. A VM runs every terminal, and only the announced one starts SSH. Launches with another rendezvous leave them alone. The first launch with a new key or bootstrap version uses its agent until the next build.

The command also holds a date. A `boot` launch renews its own after 30 days, keeping the seed. Later Grok launches on the repository remove terminals not renewed for 90 days.

## If the agent declines

SSH can be in use before the agent answers. If it declines to hold the VM after that, the launch has already succeeded, so Sortie does not [start another agent](../backend/grok.md#if-ssh-setup-stops), and it does not ask this one again. `status`, `wait`, `keepalive` and an attached session warn that Grok can recycle the VM within minutes. Copy your work off it.

Nothing watches a detached launch. Run `sortie status ID` about three minutes after one that must keep running, or launch it with `--rendezvous=tailcat`, which opens SSH only once the agent runs the setup. None of [40 agents](../labs/grok-sidebar-api.md#trials) declined. One told to decline did so about 90 seconds after the launch.

## Remove it

```sh
sortie system prune-boot
sortie system prune-boot --yes
```

Run it in a checkout of the repository. The first command lists the terminals, the second removes them, those of your other keys and computers included, and Sortie's `start` command. New VMs use the change after the next build. The next `boot` launch installs its terminal again.

## Pros

- SSH does not wait for the agent. [Forty VMs](../labs/grok-sidebar-api.md#trials) were ready in 14 to 21 s, against 36 to 109 s for five through the agent.
- No change per launch, so overlapping launches, `--replicas` and launches with another rendezvous do not disturb each other.

## Cons

- Grok only, and it relies on undocumented behavior: the agent ID file on the VM, the environment API and the file API. If one fails, SSH starts through the agent.
- Every VM of the repository runs each terminal, which looks for its file for two minutes.
- SSH opens before the agent can decline, so a refusal does not lead to a new agent.
- Your public key and the seed are stored with Grok. The file with the listener's address stays on the VM, readable by its processes, as the prompt is.
