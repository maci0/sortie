# Antigravity remote agent (experimental)

> **Experimental (disabled by default).** Antigravity enforces strict agent-environment quotas (such as a 15-environment cap returning `RESOURCE_EXHAUSTED` while old conversations stay open) and its remote agent declines tailcat SSH setup, making the backend largely unusable for general workloads. New launches, `doctor`, and Compose `up`/`scale`/`reconcile`/`rolling-update` refuse `--backend=agy` unless `SORTIE_EXPERIMENTAL_AGY=1` (or `true`) is set. Existing saved `agy` sessions remain inspectable and removable (`ls`, `inspect`, `rm`, `compose down`) without the flag.

![Sortie starts the agy TUI in tmux and requests a VM. The remote agent must set up tailcat for SSH.](../assets/diagrams/backend-agy.svg)

```sh
SORTIE_EXPERIMENTAL_AGY=1 sortie doctor --backend=agy --profile=shell
SORTIE_EXPERIMENTAL_AGY=1 sortie run --backend=agy shell
```

Sign in to Antigravity and install `agy` and tmux locally. Sortie drives the remote-agent TUI in a detached session on your default local tmux server, also when you launch from a pane of another server, and asks the agent to start tailcat with your public key and report its address to the launcher ([rendezvous](../rendezvous/README.md)). The session records that server's socket directory (`TMUX_TMPDIR`, else `/tmp`), so `ls` and `rm` find it from a cron job or service with another `TMUX_TMPDIR`. Older Sortie versions refuse these records. For any profile, `--rendezvous=gitref` checks the private GitHub origin before provisioning; VM push access remains unverified. Tailnet discovery needs a Grok runtime secret. SSH setup must finish before a profile runs.

In recorded trials, Antigravity hit its 15-environment quota (`RESOURCE_EXHAUSTED`) when previous conversations held slots and, with quota available, provisioned VMs whose agent declined SSH setup. Read the reply with `/resume`. Release closes the local CLI. The remote agent ends its turn at the release marker or its orphan timeout. End a held conversation manually with `/resume` and F4. [Trial results and terminal access](../labs/antigravity-kubernetes.md)

Preflight checks only local prerequisites; provisioning and agent consent are separate steps. If the agent declines setup, stop and inspect the conversation before retrying. For a saved session, use `sortie inspect ID` and follow [recovery](../recovery.md) before removal.
