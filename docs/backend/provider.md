# External provider

![Sortie calls the provider’s provision action, reads the handle and address from stdout and connects over SSH.](../assets/diagrams/backend-provider.svg)

With `sortie-provider-lab` on the launcher's PATH, run:

```sh
sortie doctor --backend=provider --provider=lab --profile=shell
sortie run --backend=provider --provider=lab --name labbox -d shell
sortie inspect labbox
sortie ssh labbox
```

Sortie invokes the executable's `provision` command with a session ID, SSH public key and any repeated `--provider-opt=KEY=VALUE` settings. The provider returns a machine handle and TCP SSH address. Sortie records the handle, verifies the returned host key or uses known_hosts, then runs the profile over SSH.

`sortie status ID` calls the provider's `status HANDLE`. Removal calls `release HANDLE` to delete the machine. Providers must reuse the machine when provisioning the same session again and accept release after deletion. Set a reusable provider name with `SORTIE_PROVIDER` or a [context](../setup/README.md). [Protocol, request fields and response limits](../project/architecture.md#external-providers)

## Before release

Use only a trusted provider executable. Keep it installed while its sessions exist. Pass provider-specific settings before the profile, for example `--provider-opt=region=west` if supported. Options appear on the command line, so keep credentials in the provider’s own configuration. No cloud rendezvous is used.

Collect files with `sortie cp` before `sortie rm labbox`. Unlike a plain [SSH session](ssh.md), removal asks the provider to release the machine. Preview targets with `sortie rm --dry-run labbox`.
