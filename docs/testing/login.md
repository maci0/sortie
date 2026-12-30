# Automatic supervisor startup at login

Run from checkout on x86-64 Arch Linux (readable KVM, QEMU, fakeroot, e2fsprogs, systemd, dbus-broker, repo Go toolchain + cached modules) + trusted x86-64 kernel (built-in virtio PCI, virtio block, ext4):

```sh
scripts/e2e/login.sh /boot/vmlinuz-linux
```

Builds Sortie + temp ext4 guest disk from local binaries. Offline QEMU (no NIC/host shares), boots twice (≤90s/boot), prints guest console on fail, discards disk/logs on exit.

- Both boots: verifies test user's systemd manager inactive + lingering disabled pre-serial getty PAM login.
- Boot 1: `sortie supervisor enable` registers unit; asserts enabled + inactive, seeded monitor plan pending.
- Boot 2: asserts unit succeeded + plan gone (absent-session target proves monitor ran sans remote workload).
- Exe + custom state paths contain spaces & `%` to test systemd quoting + state-dir propagation.
