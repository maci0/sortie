# Local support bundles

Run `sortie diagnose [ID]` with a saved session ID or name. Without one, it uses the current repository’s latest session, or the sole saved session outside a repository. Sortie writes a JSON bundle in the local temporary directory and prints its absolute path. With `-o json`, it prints an object with a single `path` field.

The bundle includes the format version, platform, Sortie release version when available, backend, profile, transport, rendezvous (empty for `ssh` and `provider`), keep setting, and flags indicating whether an address or agent handle was recorded. Those flags describe saved state. The command reads the local session store and makes no network requests.

The bundle omits session identifiers and names, addresses, handles, repository and path details, labels, arguments, environment variables, credentials, and logs. The file is private to the current user on filesystems supporting access controls. Review its contents before sharing and delete it when finished.
