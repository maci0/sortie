# Gust

Prepares a compile worker for [Gust](https://github.com/ywy50/gust) on Linux x86-64. Installs Bubblewrap, `curl`, `tar`, `xz` and CA certificates via apt if missing (other distros: preinstall). Then starts a Bubblewrap sandbox without network as an ordinary user, the way Gust compiles, and fails if the machine forbids it.

```sh
sortie run -d --name gust-1 gust
sortie wait gust-1
sortie logs --follow=false gust-1
gust workers set gust-1
gust workers check
```

Gust accepts only session names that start with `gust-`. `gust workers set` replaces the list, so name every worker: `gust workers set gust-1 gust-2`. The log ends with CPUs, memory, free disk and that command.

No args. `--keep` is implied: the VM stays for later builds. Worker needs no compiler or `gust` binary: Gust sends its worker program and GCC, and gets the Zig a build asks for.

- Swap: adds 8 GiB in `/var/lib/sortie-gust` if the machine has none and enough free disk. `-e GUST_SWAP_GIB=4` changes the size, `0` adds none. Failure is a warning. Swap is off after a reboot, and the next launch adds it again.
- `could not start a process in a network namespace`: user namespaces are blocked, by AppArmor (`kernel.apparmor_restrict_unprivileged_userns`) or a container's seccomp rules. Allow them or use another machine.
- Persistent SSH: `sortie rm` keeps packages and swap.
