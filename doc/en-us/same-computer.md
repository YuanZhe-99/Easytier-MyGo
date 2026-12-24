# Same computer

When another computer running EasyTier MyGo shares two or more active networks with this computer (for example, an EasyTier mesh and a Tailscale tailnet, or two separate EasyTier networks), the daemon automatically recognizes that those virtual IP addresses belong to the **same physical machine**, groups them under one entry in **Settings › Same computer**, and — when enabled in **Fusion mode** — spreads new outgoing connections across all healthy paths weighted by latency and direct connectivity. No manual pairing or account linking is required.

## Display names

**Settings › Same computer** labels each recognized peer with a clear, human-readable title:
- Existing user-assigned aliases, Tailscale admin-console machine names, and custom device capitalizations are preserved first.
- Machine-style local hostnames such as `MacBook-Pro.local` or `Mac-mini.local` are formatted cleanly as **MacBook Pro** and **Mac mini** (while multi-label domain names remain intact).
- If two distinct computers share the same display title, a path address is appended to distinguish them.

Formatting affects only the visual heading: cryptographic proofs, computer IDs, raw hostnames, MyGo DNS records, routing tables, and per-computer exclusion IDs remain unchanged, and no extra OS metadata is transmitted over the wire.

## Computer ID

- **Ed25519 identity**: On first startup, each daemon generates an Ed25519 key pair in `<state>/computer.json` (`samehost.LoadIdentity`, mode `0600`). The **Computer ID** shown in the UI and CLI is the first 8 bytes (16 hex characters) of the SHA-256 hash of the public key. The private key never leaves its file and never appears in API snapshots, logs, events, or diagnostic exports.
- **Clone detection**: `computer.json` also records a hash of the operating system's hardware/machine identifier (`/etc/machine-id` on Linux, `MachineGuid` on Windows, `IOPlatformUUID` on macOS). If a disk image or virtual machine is cloned onto another host, the machine ID mismatch triggers generation of a fresh key pair so clones never impersonate the original computer.
- **Per-daemon state**: Because the unprivileged user daemon and the privileged helper use separate state directories, each holds its own computer ID; switching run modes simply adopts that daemon's ID.

## Recognition

Every running desktop daemon listens on TCP port `25880` (`samehost.Port`) bound to each active network's virtual IP (and `127.0.0.1` for userspace/`no_tun` engines where inbound virtual TCP forwards to loopback). Verification uses a single-round-trip newline-delimited JSON protocol (`mygo-same/1`) bounded by a 3-second timeout:

| Request | Response |
|---|---|
| 32-byte random nonce + the exact virtual IP address dialed | For every running network on the responder that owns that dialed address: an Ed25519 signature over `(nonce, dialed_ip, public_key)`, an HMAC network membership tag, the responder's public key, and its hostname |
| Lightweight keepalive probe | Empty acknowledgment used to measure path round-trip latency (RTT) |

- **Anti-forwarding proof**: A responder signs only for virtual addresses currently owned by its own active networks. Because the signed statement binds the exact destination IP dialed, an intermediate peer cannot relay a challenge to a third machine and claim that machine's identity.
- **Network membership tag**: Each signature is accompanied by an HMAC keyed with material known only to members of that specific network — derived from `(network_name, network_secret)` of the frozen running revision for EasyTier, or from the tailnet name for Tailscale. Even if two unrelated networks use overlapping virtual IPs, proofs from one network cannot validate on another.
- **Discovery cadence**: Active discovery runs in **Fusion mode** ([run-modes.md](run-modes.md)), dialing online non-relay peers through `netmux.DialBackend` (up to 8 concurrent probes: immediately on peer appearance, every 60 s for verified peers, and every 5 minutes for non-MyGo peers). Peers not running EasyTier MyGo simply fail to answer on port 25880 and continue working normally; self-loops returning this computer's own public key are ignored. In **Independent mode**, the daemon still answers inbound port-25880 challenges for remote Fusion peers, while disarming outbound discovery and reporting `needs-fusion`.
- **Windows Firewall**: On Windows, the privileged helper registers a program-scoped inbound firewall rule (`EasyTier MyGo - same computer`, TCP port 25880) on startup and removes it cleanly on uninstallation.

## Paths

Each verified `(computer, network, virtual IP)` tuple forms a **path**. Computers reachable over two or more paths appear in **Settings › Same computer** and `easytier-mygo-ctl computers`.

- **Health probes**: Every active path is probed every 10 seconds on TCP port 25880. Two consecutive missed probes mark the path down; a single successful probe marks it up again with an updated RTT measurement. Direct vs. relayed status comes from the underlying engine's peer telemetry.
- **Graceful path loss**: When a peer disconnects from one network (or one network is stopped locally), that path marks down immediately while remaining registered for 5 minutes so applications dialing that network's virtual IP seamlessly fail over across the computer's remaining active paths. Returning paths are re-verified cryptographically before carrying traffic.
- **Path weights**: Healthy paths receive connection weight `1000 / (RTT_ms + 10)` (using 50 ms before the first RTT sample), halved when relayed (`weight`). Down paths receive weight `0`.
- **Activity events**: Path transitions emit `computer` (`path-changed`: `up`, `down`, or `gone`) events in the Activity log without triggering engine restarts.

## Spreading connections

In **Fusion mode**, `internal/netmux` spreads new outgoing connections from this computer across all healthy paths of a recognized multi-network computer (`Mux.SetComputers`). Nothing is bridged or forwarded between networks, and remote networks' ACLs remain enforced by the destination host.

- **Unified Fusion data plane**: Connection spreading operates natively inside `internal/netmux` across both **Privileged Fusion TUN** (`EasyTier MyGo` / `utun` / `etmygo0`) and **No-privileges Fusion Proxy** (`127.0.0.1:10808`). Applications keep dialing whichever virtual IP or DNS name they normally use.
- **Per-connection routing and failover**: Each new outgoing TCP connection resolves an ordered candidate list (`RouteTable.ResolveCandidates`, led by weighted `ComputerPaths.Pick()`) and automatically fails over to the next working path if dialing the primary path fails; once established, a TCP stream stays pinned to its chosen path for its entire lifetime. Downed paths retain an exact `/32` or `/128` host route on the Fusion TUN while any sibling path stays healthy so applications dialing the downed address fail over transparently. Outgoing UDP routing is protocol-safe: UDP addressed directly to an active non-UDP backend (such as EasyTier) is never redirected onto another engine, TCP-only paths are excluded when spreading UDP across sibling networks, and multiple UDP-capable paths spread and fail over cleanly. Inbound connections initiated by remote peers remain on their arriving network.
- **Zero-idle timer discipline**: When Same computer spreading is turned off, Independent mode is active, or fewer than two networks are running, the discovery loop disarms its background timer completely (`sameNextTick == 0`) and wakes on configuration or network state changes.
- **Controls**: While in Beta, connection spreading defaults to off (`Settings.NoBalance = true`). Enable or disable it globally or exclude individual computers in **Settings › Same computer** or via `easytier-mygo-ctl computers balance on|off` and `easytier-mygo-ctl computers exclude|include <computer-id>`.

## Local API

| Request or Field | Purpose |
|---|---|
| `computers` → `Response.Computers` | Returns this daemon's Computer ID, overall balancing state (`on`, `off`, `needs-fusion`, `needs-helper`, `unsupported`, or `error`), active spread connection count, and each recognized computer with its display name, exclusion flag, and per-path metrics |
| `PeerInfo.Computer` | Attached to peer rows belonging to a recognized multi-network computer (carries its Computer ID, sibling network names, and whether spreading is active) |
| `Settings.NoBalance`, `Settings.NoBalanceComputers` | Global opt-out toggle (default `true` during Beta) and list of excluded Computer IDs |
