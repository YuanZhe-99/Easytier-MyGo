# EasyTier upstream

This reference documents the upstream [EasyTier](https://github.com/EasyTier/EasyTier) behaviors, loopback RPC and CLI schemas, configuration rules, and Android FFI contracts that EasyTier MyGo relies on. Re-verify these invariants whenever updating the pinned EasyTier version.

## Releases

- **Manifest & pins**: Pinned in `third_party/easytier.json` (`bundled` for desktop and Android, optional `android_bundled` override when Android differs, cross-platform `tested`, per-OS `tested_by_os`, plus per-platform archive URLs and SHA-256 digests). `go run ./tools/deps check` compares `bundled` against upstream's latest stable GitHub release.
- **Release archives**: Named `easytier-<os>-<arch>-<tag>.zip` (`linux|macos|windows`, `x86_64`, `aarch64` on Linux/macOS, `arm64` on Windows). Each archive contains a single top-level folder holding `easytier-core`, `easytier-cli`, and unused web-console binaries; Windows archives also include `wintun.dll`, `Packet.dll`, and `WinDivert64.sys`.
- **Checksum verification**: `v2.6.4` publishes per-asset SHA-256 digests in GitHub's `assets[].digest` API field; `v2.7.x` releases also publish a standalone `SHA256SUMS` asset.
- **UPX decompression**: Upstream Linux and Windows binaries ship UPX-packed, adding ~250 ms of decompression overhead per `easytier-cli` invocation compared to ~3–4 ms unpacked. Both `tools/deps fetch` (at build time) and `internal/cores` (on runtime downloads) unpack binaries automatically with bundled `upx -d` (macOS archives are not UPX-packed).
- **Version pairing & license**: Always execute `easytier-core` and `easytier-cli` from the exact same release tag (`v2.6.x` and `v2.7.x` use distinct internal management RPC wire schemas). Upstream binaries are licensed under **LGPL-3.0**.

## Management RPC and CLI contract

- **Read-only loopback RPC observer (`internal/coreadapter`)**: For recognized official `v2.7.2` binaries (full and mini), one persistent observer per running process queries `ShowNodeInfo`, `ListPeer`, and `ListRoute` directly over the instance's loopback management port without spawning a CLI child process per poll. The observer skips raw node configuration text, rejects malformed or transaction-mismatched frames (classifying malformed replies as collector errors), reconnects broken sockets only at the start of a new observation round, falls back automatically to `easytier-cli` if the runtime version mismatches, and closes its socket cleanly when the worker stops or swaps binaries.
- `easytier-cli -o json node`: Returns local node status; its `config` field embeds the full runtime TOML including `network_secret` (which the daemon scrubs immediately before caching or logging).
- `easytier-cli -o json peer` vs. `-v -o json peer`: Plain `peer` formats byte counts and latency as human-readable strings; `-v -o json peer` returns raw route/connection pairs with numeric counters required for accurate throughput differentiation.
- **Single vs. multi-instance JSON**: With one running instance, JSON output is a single object; with multiple instances on one RPC portal, output wraps into `[{instance_id, instance_name, result}]` (detected and rejected as `ErrMultiInstance`).
- **Failure signatures**:
  - Instance exited while daemonized process stayed alive: `peer` exits with status `1` and `no running instances found`.
  - Unreachable RPC portal: first line starts with `Error: failed to get manage client` with `Connection refused` or `failed to connect to server`.
- `easytier-core --check-config -c FILE`: Validates TOML syntax and schema without binding ports, opening TUN adapters, or requiring elevated privileges.

## Schema compatibility across v2.6 and v2.7

Desktop and Android bundle stable `v2.7.2` (`third_party/easytier.json`; `v2.7.1` remains marked tested on macOS, Linux, and Android via `tested_by_os`):

- **JSON serialization formats (`v2.6.x` vs. `v2.7.x`)**: In `v2.7.x`, 64-bit counters (`rx_bytes`, `latency_us`, …) serialize as quoted decimal strings rather than JSON numbers, `nat_type` (`"Symmetric"`) and `secure_auth_level` (`"NetworkSecretConfirmed"`) serialize as enum names rather than integers, default-valued fields may be omitted, and `feature_flag` includes a non-boolean `overlay_owner_peer_id` (`uint32`) field for addressless DERP overlay routing peers. `internal/coreadapter` transparently decodes both representations (`coreadapter.Uint64`, `NatType.UnmarshalJSON`, `SecureAuthLevel.UnmarshalJSON`, `FeatureFlags`), verified against captured `v2.6.4`, `v2.7.0`, `v2.7.1`, and `v2.7.2` fixtures in `internal/coreadapter/testdata`. `internal/supervisor` excludes addressless overlay peers (`FeatureFlags.IsOverlay`) from device counts and peer lists while keeping their ring connection counters in traffic rate samples.
- **TOML configuration schemas**:
  - `[vpn_portal_config]` rejects unknown keys: `v2.6.x` requires `client_cidr`, whereas `v2.7.x` uses `wireguard_listen`, optional `wireguard_private_key`, `enabled`, and named `[[vpn_portal_config.clients]]` entries (`name`, `virtual_ip`, `groups`).
  - `v2.7.x` supports top-level `tcp_stun_servers`, `[flags] socket_mark`, `[flags] prefer_peer_relay`, `[[managed_credentials]]`, `derp://` peer URIs (requiring secure mode and a ≥16-byte network secret containing at least two character classes), and optional `comment` descriptions on `[[port_forward]]` blocks (`configdoc.PortForward.Comment`).
  - `configdoc.VersionConflicts` detects schema mismatches against a profile's selected core version ahead of time and warns in the GUI editor; applying runs `--check-config` against that active core binary.

## EasyTier mini

`EasyTier/easytier-mini` (LGPL-3.0) is an optional compact (~2.4 MB, unpacked) build of the EasyTier runtime:

- **Packaging & CLI pairing**: Archives (`easytier-mini-<os>-<arch>-<tag>.zip`) contain only `easytier-mini` (plus `wintun.dll` on Windows) without a dedicated CLI. `internal/cores` pairs it with the matching tag's full `easytier-cli` (`<state>/cores/mini-<tag>/`), which queries mini's read-only RPC for `node` (omitting `config`), `peer`, `-v peer`, `route`, and `connector`.
- **CLI flags & fixed RPC port**: Accepts only `-c/--config`, `-w/--config-server`, `--machine-id`, `--hostname`, and `--secure-mode` (no `--check-config` and no `--rpc-portal`). Management RPC is hardcoded to `127.0.0.1:15888`, restricting execution to at most one active mini network per computer.
- **Supported feature subset**: Supports `tcp://` and `udp://` peers/listeners, TUN and `no_tun` (`smoltcp`), DHCP, STUN, UDP hole punching, and AES-GCM (falling back from ChaCha20). Silently ignores QUIC/KCP/WSS transports, subnet proxying (`proxy_network`), exit nodes, SOCKS5, port forwarding, WireGuard portal, MagicDNS, UPnP, TCP hole punching, and compression — all of which `configdoc.StripForMini` strips cleanly when creating a mini copy.

## Verified engine quirks and runtime projections

- **Localhost dialing**: Two `easytier-core` instances on the same host will not complete handshakes over `127.0.0.1` because connectors bind sockets to physical network interfaces; local tests and same-host peers must dial an interface IP (`tcp://<iface-ip>:<port>`).
- **Explicit RPC portals**: `--rpc-portal` defaults to `15888` if omitted; the supervisor always allocates an explicit port from `25888` upward.
- **Built-in MagicDNS (`accept_dns`)**: Upstream MagicDNS activates only on IPv4 TUN networks, intercepting `100.100.100.101:53`, binding `127.0.0.1:49813`, and modifying OS DNS (`NameServer` / NRPT on Windows, `/etc/resolver` on macOS, `systemd-resolved` D-Bus or unmanaged single-resolver `/etc/resolv.conf` on Linux) with 1-second TTL `A`-only records. Setting `accept_dns = false` in MyGo's projected runtime TOML disables EasyTier's DNS listener and OS mutations while keeping peer hostnames and IPv4/IPv6 routes intact in RPC output for MyGo DNS ([dns.md](dns.md)).
- **Exit-node routing & IPv4-only NAT**: Configuring `exit_nodes` in EasyTier forwards non-local packets that enter the EasyTier TUN or SOCKS5 proxy, without installing OS default routes (and EasyTier's `routes = ["0.0.0.0/0"]` uses low-priority metrics, collides with macOS `default`, and disables `proxy_cidrs`). `internal/exitroute` therefore manages crash-journaled split default routes (`0.0.0.0/1` and `128.0.0.0/1`) plus `/32` underlay bypasses. Because EasyTier's built-in NAT (`gateway/{tcp,udp,icmp}_proxy.rs` and `gateway/socks5.rs`, upstream issue #2464) drops non-IPv4 packets, EasyTier global exit routing installs IPv4 split defaults only and reports `IPv6Bypassed` when the host has an IPv6 default route.
- **Fusion userspace projection & SOCKS5 half-close**:
  - Projecting `flags.no_tun = true`, `flags.use_smoltcp = true`, `flags.accept_dns = false`, and `socks5_proxy = "socks5://127.0.0.1:<port>"` lets `internal/netmux` dial virtual peers and exit targets without modifying saved TOML documents. Under `--no-tun` + `--use-smoltcp`, inbound virtual TCP connections forward natively to `127.0.0.1:<port>`, keeping `samehost.Server` (`127.0.0.1:25880`) reachable.
  - EasyTier's SOCKS5 server implements TCP `CONNECT` only (no `UDP ASSOCIATE`; `netmux.TUNBridge` bridges UDP-53 DNS over RFC 1035 TCP-53). Alongside upstream timeouts for stalled half-closed SOCKS5 transfers, `fsutil.RaiseFileLimit` (`MyGo-Helper/fsutil`) raises daemon `RLIMIT_NOFILE` on startup and `netmux` (`relayTCP`) bounds post-`FIN` drain to 5 seconds for defense in depth across installed core versions.

## Android library (`libeasytier_ffi.so`)

On Android, `internal/etffi` loads `easytier-contrib/easytier-ffi` (`aarch64-linux-android`, built from `v2.7.2`, 16 KB page-aligned):

- **Exported C ABI**: `parse_config`, `run_network_instance`, `set_tun_fd`, `collect_network_infos`, `retain_network_instance`, `get_error_msg`, and `free_string`.
- **Socketpair packet link**: Accepts an `AF_UNIX` `SOCK_DGRAM` or `SOCK_SEQPACKET` file descriptor (one raw IP packet per datagram, no PI header). EasyTier sets non-blocking mode without taking close ownership; `internal/etffi` retains descriptor ownership until `retain_network_instance` confirms shutdown.
- **Buffer sizing**: `collect_network_infos` writes up to the caller's capacity and silently truncates at the limit; `etffi` frees all native strings, retries with an expanded buffer when full, and treats oversized payloads as collection errors rather than false instance exits.
- **Attach timing invariant**: `set_tun_fd` **must** be called *after* `collect_network_infos` first reports `my_node_info` for the instance. Calling `set_tun_fd` immediately after `run_network_instance` causes `Instance::run` to overwrite the early NIC context with a dummy packet sink once listeners finish initializing, silently dropping all packets despite emitting `TunDeviceReady`.
- **JSON field encoding**: `collect_network_infos` returns `running`, `error_msg`, `dev_name`, `my_node_info`, `events`, `routes`, `peers`, and `peer_route_pairs`, encoding IPv4 addresses as 32-bit big-endian integers (e.g. `{"addr": 177211649}` → `10.144.9.1`).

## Privileges

Creating a kernel TUN adapter requires `Administrator` + `wintun.dll` on Windows, `root` (`utun`) on macOS, or `CAP_NET_ADMIN` on Linux; `no_tun = true` requires zero elevated privileges. Whereas the upstream EasyTier desktop GUI elevates the entire GUI process, EasyTier MyGo keeps the GUI unprivileged and isolates privileged networking inside `easytier-mygo-svc` ([run-modes.md](run-modes.md)).
