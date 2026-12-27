# Same computer

EasyTier MyGo assigns every device a unified `4x4` **Node ID** (`e4a9 1c08 7b3d 2f10`) and automatically recognizes other devices running EasyTier MyGo across single or multiple shared EasyTier and Tailscale networks without manual pairing or account linking. Every verified peer displays its `Node ID` and registered sibling MyGo services on peer rows and under **Settings › Same computer**; when another device shares **two or more** active networks with this computer, its virtual IP addresses group under one multi-path entry and — when enabled in **Fusion mode** — new outgoing connections spread across healthy paths weighted by latency and direct connectivity.

## Display names

**Settings › Same computer** labels each recognized peer with a clear, human-readable title:
- Existing user-assigned aliases, Tailscale admin-console machine names, and custom device capitalizations are preserved first.
- Machine-style local hostnames such as `MacBook-Pro.local` or `Mac-mini.local` are formatted cleanly as **MacBook Pro** and **Mac mini** (while multi-label domain names remain intact).
- If two distinct computers share the same display title, a path address is appended to distinguish them.

Formatting affects only the visual heading: unified `Node ID`s, cryptographic Ed25519 proofs, computer key IDs, raw hostnames, MyGo DNS records, routing tables, and per-computer exclusion IDs remain unchanged, and no extra OS metadata is transmitted over the wire.

## Computer ID

EasyTier MyGo separates deterministic device addressing from cryptographic multi-path ownership into two distinct identifiers:

- **Unified `4x4` Node ID (`MyGo-Network/nodeid`)**: Derived deterministically as the first 8 bytes (`16` lowercase hex characters, formatted in four groups of four such as `e4a9 1c08 7b3d 2f10`) of `HMAC-SHA256("mygo/node-id/v1", ...)` over the operating system's installation fingerprint (`MachineGuid` + system boot volume serial on Windows, `/etc/machine-id` on Linux, `IOPlatformUUID` + APFS data volume UUID on macOS) and via `MyGoIdentityProvider` **Earliest-Timestamp Wins** consensus bound to `ANDROID_ID` across official MyGo sibling APKs on Android ([app-assistant.md](app-assistant.md)). Because derivation depends on the OS installation rather than per-daemon state folders, **No privileges** (`HostUser`), the **Privileged helper** (`HostHelper`), **Android** (`HostAndroid`), and sibling MyGo apps on the same device all report the exact same `Node ID`.
- **Ed25519 cryptographic key (`<state>/computer.json`)**: On first startup, each daemon generates a random CSPRNG Ed25519 key pair in `<state>/computer.json` (`samehost.LoadIdentity`, mode `0600`). `KeyID` (the first 8 bytes / 16 hex characters of `SHA-256(public_key)`) is the cryptographic identity required to merge multiple network paths for Fusion connection spreading. The private key never leaves its file, is never derived from `NodeID` or hardware serials, and never appears in API snapshots, logs, events, or diagnostic exports — knowing a machine's `MachineGuid` or `NodeID` can never forge a challenge response or hijack traffic.
- **Clone and backup-restore safety**: `computer.json` records a hash of the OS machine ID so cloning a disk image or VM onto another host automatically generates a fresh Ed25519 key pair; combining boot/data volume identifiers on Windows and macOS and binding Android's cached `mygo_node_id.json` to `self_android_id` likewise prevents cloned or restored systems from colliding on `Node ID`.

## Recognition

Recognition uses TCP `25880` (`samehost.Port`). The daemon can answer on active virtual addresses, desktop userspace paths forwarded to loopback or Android `netmux.UserspaceStack`. Reachability depends on engine forwarding and firewall rules. The single-round-trip challenge uses newline-delimited JSON (`mygo-same/1` with authenticated `mygo-same-ext/2` extensions) with a three-second timeout.

| Request | Response |
|---|---|
| 32-byte random nonce + exact virtual IP dialed + optional `NetKey` membership HMAC (`auth`) | For every running network on the responder owning that dialed IP: an Ed25519 signature over `(nonce, dialed_ip, public_key)`, an HMAC network membership tag, the public key, and hostname — plus, only when `auth` proves valid network membership, an extended Ed25519 signature (`ExtSig`) over the responder's `4x4` `NodeID` and local sibling MyGo `Services[]` |
| Lightweight keepalive probe | Empty acknowledgment used to measure path round-trip latency (RTT) |

- **Anti-forwarding proof**: A responder signs only for virtual addresses currently owned by its own active networks. Because the signed statement binds the exact destination IP dialed, an intermediate peer cannot relay a challenge to a third machine and claim that machine's identity.
- **Mutual network membership tags**: Both the responder's proof tag and the requester's `auth` token are HMACs keyed with `MyGo-Network/netkey` (`EasyTierKey(network_name, network_secret)` from the frozen running revision, or `TailscaleKey(tailnet)`). Even when unrelated networks use overlapping virtual IPs, proofs from one network cannot validate on another, and a caller that cannot prove membership in that network never learns the responder's `NodeID` or registered `Services[]`.
- **Discovery cadence** applies across single and multiple networks in Independent and Fusion modes. Background and on-demand requests share eight slots. An unverified peer gets retries after 5, 15 and 45 seconds following the initial failure. Reappearance or a relay-to-direct transition can reset that budget. Elapsed time between scans alone cannot reset it. Explicit refresh still respects exhausted retries. Passive inbound mode suspends active discovery. Internal port 25880 traffic does not count as Android user activity.
- On a hidden Android phone, periodic discovery also stops without a full topology subscription or an active lease. A scoped lease alone schedules discovery only on its selected network. Inbound recognition remains available on running networks.
- **Identity and services** have distinct lifetimes. If platform Node ID is unavailable, the daemon leaves it empty and never substitutes a signing key ID. Verified paths normally refresh every 60 seconds. Changes to service ports, protocols or metadata update the view. `ErrNoProof` invalidates proof immediately. Other failures clear it once five minutes have elapsed since successful verification. Short failures may leave an older advertisement visible, so check reachability before use.
- **Windows Firewall**: On Windows, the privileged helper registers a program-scoped inbound firewall rule (`EasyTier MyGo - same computer`, TCP port 25880) on startup and removes it cleanly on uninstallation.

## Paths

Every verified `(computer, network, virtual IP)` tuple forms a **path**:
- **Single- and multi-network visibility**: Any peer verified on at least one path populates `PeerInfo.Computer` (surfacing its `4x4` `Node ID` and registered MyGo app service badges on peer rows and in **Recognized MyGo devices** under **Settings › Same computer**, as well as through the [App Network Assistant](app-assistant.md) `peers` and `resolve` calls).
- **Multiple paths** group by the same Ed25519 public key. With Fusion balancing enabled, recent application traffic for a verified computer makes its paths eligible for probes at ten-second intervals. DNS and recognition probes do not keep the device active. Two misses mark a path down and one reply restores it. Weight rounding and a 5% threshold suppress small changes. Withdrawals apply immediately.
- **Service lifetime.** Each verified path holds its own service list for up to 75 seconds. A failed check shortens the remaining lifetime to at most 15 seconds. A signed withdrawal takes effect immediately. A late reply cannot restore an older port.
- **Graceful path loss & weights**: Fusion failover can retain a departed verified path as down for up to five minutes. Healthy paths receive weight `1000 / (RTT_ms + 10)` (50 ms initial estimate, halved when relayed); down paths receive weight `0`. Path transitions emit `computer` (`path-changed`: `up`, `down`, `gone`) events without restarting engines.

## Spreading connections

In **Fusion mode**, `internal/netmux` spreads new outgoing connections from this computer across all healthy paths of a recognized multi-network computer (`Mux.SetComputers`, requiring `>= 2` paths proven by the same Ed25519 public key). In **Independent mode**, peer `Node ID` and service discovery remain active while connection spreading reports `needs-fusion`. Nothing is bridged or forwarded between networks, and remote networks' ACLs remain enforced by the destination host.

- **Unified Fusion data plane**: Connection spreading operates natively inside `internal/netmux` across both **Privileged Fusion TUN** (`EasyTier MyGo` / `utun` / `etmygo0`) and **No-privileges Fusion Proxy** (`127.0.0.1:10808`). Applications keep dialing whichever virtual IP or DNS name they normally use.
- **Per-connection routing and failover**: Each new outgoing TCP connection resolves an ordered candidate list (`RouteTable.ResolveCandidates`, led by weighted `ComputerPaths.Pick()`) and automatically fails over to the next working path if dialing the primary path fails; once established, a TCP stream stays pinned to its chosen path for its entire lifetime. Downed paths retain an exact `/32` or `/128` host route on the Fusion TUN while any sibling path stays healthy so applications dialing the downed address fail over transparently. Outgoing UDP routing is protocol-safe: UDP addressed directly to an active non-UDP backend (such as EasyTier) is never redirected onto another engine, TCP-only paths are excluded when spreading UDP across sibling networks, and multiple UDP-capable paths spread and fail over cleanly. Inbound connections initiated by remote peers remain on their arriving network.
- **Controls**: While in Beta, connection spreading defaults to off (`Settings.NoBalance = true`). Enable or disable it globally or exclude individual computers in **Settings › Same computer** or via `easytier-mygo-ctl computers balance on|off` and `easytier-mygo-ctl computers exclude|include <computer-id>`.

## Local API

| Request or Field | Purpose |
|---|---|
| `Info.NodeID`, `Computers.Self`, `Computers.KeyID` | Carries this device's unified 16-hex `NodeID` (`localapi.FormatNodeID` formats `4x4` groups; identical across `HostUser`, `HostHelper`, and `HostAndroid`) alongside the daemon's Ed25519 `KeyID` |
| `computers` → `Response.Computers` | Returns `Self`, `KeyID`, balancing state (`on`, `off`, `needs-fusion`, `needs-helper`, `unsupported`, or `error`), spread connection count, multi-network `List`, and all verified MyGo devices (`Peers`) with `NodeID` and `Services[]` |
| `PeerInfo.Computer` | Attached to every verified single- or multi-network MyGo peer (carries Ed25519 `ID`, unified `NodeID`, sibling network names `Others` when multi-network, `Balanced`, and registered `Services[]`) |
| `Settings.NoBalance`, `Settings.NoBalanceComputers` | Global opt-out toggle (default `true` during Beta) and list of excluded Ed25519 computer IDs |
