# Local external provider end-to-end test

Run from the checkout.

```sh
scripts/e2e/provider.sh
```

Use Linux with the same prerequisites as the [local SSH tests](README.md).
The runner builds Sortie with module downloads disabled and puts a fixture
`sortie-provider-loopback` on its temporary PATH. The fixture returns an
ephemeral loopback SSH address and host key. Sortie uses a generated client
key, isolated state and a private tmux socket. The test needs no cloud
resources, SSH daemon configuration or host setup changes.

- The lifecycle case checks the provision request's protocol, session ID,
  public key and repeated options. Sortie connects using the provider's
  host key, runs a script over SSH, and reports both machine and workload
  status. Removal calls release with the provisioned handle and clears
  local session state and the remote session directory.
- The rollback case returns an early handle without an address. The launch
  fails before SSH, releases the handle and removes the local record.

To run only the rollback case, pass a Go test filter.

```sh
scripts/e2e/provider.sh -run '^TestLocalProvider$/^early_handle_rollback$'
```
