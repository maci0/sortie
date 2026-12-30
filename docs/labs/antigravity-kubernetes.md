# Antigravity k0s compatibility

k0s worker join unverified; separate from Grok cluster/net. [VM benchmarks](vm-benchmarks.md) · [Remote agents](https://antigravity.google/docs/remote-agents/)

- **Direct routing:** 2 guests shared `192.168.0.2`; socat probe got own nonce over loopback.
- **Kernel:** `sudo` TUN ok; WireGuard device type rejected.
- **k0s reg:** bootstrapped via auth WebSocket relay + bridge CNI; kubelet CSR approved, no Node registered / lease renewed.
- **Access:** managed terminal worked post-SSH refusal; each conversation = fresh env.
