# EasyTier upstream

Facts about EasyTier that this application depends on. Each was verified against the stated
version; re-check them when the bundled version moves.

## Releases

- Pinned in `third_party/easytier.json` (desktop `bundled`, Android `android_bundled`, cross-platform
  `tested`, per-OS `tested_by_os`, per-platform URL and SHA-256). `go run ./tools/deps check`
  compares `bundled` with the latest stable release.
- Asset names: `easytier-<os>-<arch>-<tag>.zip` with `linux|macos|windows` and `x86_64`, plus
  `aarch64` for Linux and macOS but `arm64` for Windows. Each archive has one top-level directory
  holding `easytier-core`, `easytier-cli` and the web console binaries (unused here). Windows
  archives also carry `wintun.dll`, `Packet.dll` and `WinDivert64.sys`.
- Checksums: v2.6.4 publishes none as a file; the GitHub API's `assets[].digest` carries SHA-256.
  From v2.7.0 a `SHA256SUMS` asset exists.
- **The release executables are UPX-packed.** Every start decompresses them, which costs about
  250 ms of CPU per `easytier-cli` call (v2.6.4, Linux x86_64, measured 2026-10-16); unpacked, the
  same call takes about 3 ms, and a real query against a running core (`node`, `-v peer`, `peer`,
  `route`) about 4 ms. `tools/deps fetch` unpacks them with `upx -d`.
- Always ship `easytier-core` and `easytier-cli` from the same release; their RPC client changed in
  v2.7.0.
- License: LGPL-3.0.

## CLI contract (v2.6.4 – v2.7.1)

- `-o json node` returns node info. Its `config` field holds the full TOML including
  `network_secret`.
- `-o json peer` returns display rows (byte counts and latency as strings); `-v -o json peer`
  returns route/connection pairs with raw counters, which traffic rates need.
- With one instance the JSON is the value itself; with several it is
  `[{instance_id, instance_name, result}]`.
- No running instance: `peer` fails with `no running instances found` (exit 1).
- RPC unreachable: the first line is `Error: failed to get manage client`, the body contains
  `Connection refused` or `failed to connect to server`.
- `service status` ignores `-o json` and prints `Service is running`, `Service is stopped` or
  `Service is not installed` (requires administrator rights on Windows).
- `easytier-core --check-config -c FILE` parses a config without starting a network; it does not
  check ports, TUN or permissions.

## Changes in v2.7.0 / v2.7.1

Verified 2026-10-16 with `v2.7.0-8b7f1f01` and 2026-11-21 with `v2.7.1-0d9c52b1` (upstream still marks
v2.7.x as pre-release on GitHub; desktop bundled core stays on stable `v2.6.4` after `v2.7.1`
regressed WinTun creation on Windows, while `v2.7.1` is marked tested on macOS and Linux via
`tested_by_os` and bundled on Android via `android_bundled`): 64-bit counters (`rx_bytes`,
`latency_us`, …) are quoted strings, NAT types (`"Symmetric"`) and `secure_auth_level`
(`"NetworkSecretConfirmed"`) are enum names, and default-valued fields are omitted. The adapter
accepts both forms (`coreadapter.Uint64`, `NatType.UnmarshalJSON`, `SecureAuthLevel.UnmarshalJSON`);
fixtures for v2.6.4 (desktop bundled), v2.7.0 and v2.7.1 live in `internal/coreadapter/testdata`.

Configuration, read from the v2.7.0 / v2.7.1 source (`easytier-core/src/config/toml.rs`) and checked
live on 2026-10-28 and 2026-11-21 (the live adapter test passes; `--check-config` accepts the
documents):

- `[vpn_portal_config]` refuses unknown keys. `client_cidr` (v2.6) is gone; the portal is
  `wireguard_listen`, an optional `wireguard_private_key` and `enabled`, and named clients in
  `[[vpn_portal_config.clients]]` (`name`, `virtual_ip` with its prefix, `groups`). v2.6.4 in turn
  requires `client_cidr`, so no portal document works on both.
- New keys: `tcp_stun_servers` (top level), `[flags] socket_mark` (Linux, CAP_NET_ADMIN),
  `[flags] prefer_peer_relay`, and `[[managed_credentials]]`. v2.6.4 ignores unknown top-level
  keys.
- `--config-server` needs a full URL (`udp://host:22020/TOKEN`); this application does not pass
  it.
- `configdoc.VersionConflicts` names what a network's core version refuses or ignores; the
  editor shows it. Applying runs `--check-config` with the network's own core.

## EasyTier mini (v2.7.0)

A compact client built from the same source, released apart in `EasyTier/easytier-mini`
(LGPL-3.0). Read from `easytier-contrib/easytier-mini` and the compact runtime
(`compact_runtime_core_host_config`), verified live on 2026-10-28:

- Assets: `easytier-mini-<os>-<arch>-<tag>.zip` with the same platform names; the files sit at the
  archive's root: `easytier-mini` alone (plus `wintun.dll` on Windows), about 2.4 MB, not
  UPX-packed. The GitHub API publishes each asset's SHA-256, and `SHA256SUMS` exists.
- No CLI of its own. Its read-only management RPC answers the full release's `easytier-cli` of
  the same tag for `node`, `peer`, `-v peer`, `route` and `connector`; `node` carries no `config`
  field. The core manager installs mini with that CLI (`mini-<tag>`).
- Arguments: `-c/--config`, `-w/--config-server`, `--machine-id`, `--hostname`, `--secure-mode`;
  anything else is refused. No `--check-config`; a document that does not load ends the process.
- The management port is fixed at `127.0.0.1:15888` (`--rpc-portal` and `rpc_portal` are not
  read), so one mini process runs per computer.
- It runs `tcp://` and `udp://` listeners, mapped listeners and peers, TUN or `no_tun`
  (smoltcp), DHCP, STUN, UDP hole punching and AES-GCM. It silently ignores other URL schemes,
  subnet proxy (`proxy_network`), exit nodes (using or being one), SOCKS5, port forwarding, the
  WireGuard portal, public IPv6 addresses, MagicDNS, KCP and QUIC proxying, UDP broadcast relay,
  UPnP, TCP hole punching and compression; ChaCha20 falls back to AES-GCM.
  `configdoc.StripForMini` removes exactly these from a copy.
- A v2.7.0 core and a mini node peer directly over TCP.

## Verified quirks

- Two local cores do not handshake over loopback: the connector binds source addresses to
  interfaces, so dial the machine's interface address instead (`tcp://<iface-ip>:<port>`).
- `--rpc-portal` defaults to 15888 when unset; always pass an explicit port.
- Without `--daemon`-style supervision a core can be alive with no running instance; health checks
  cover this.
- MagicDNS (v2.6.4 source, `instance/dns_server`): with `[flags] accept_dns = true` a node
  publishes an A record `<hostname>.<zone>` for every route with a hostname. The zone is
  `[flags] tld_dns_zone`, `et.net.` by default (`DEFAULT_ET_DNS_ZONE`); the hostname is used as it
  is, so names with spaces or dots do not form a single label.
  - It starts only on a TUN network with an IPv4: it intercepts UDP 53 to the virtual address
    `100.100.100.101` in the device pipeline (with a `/32` route), and on each computer the core
    that first binds `tcp://127.0.0.1:49813` serves for all; records have a TTL of 1 s, include
    the local node, carry no AAAA or PTR, and duplicated hostnames add to one name; other names
    are forwarded to the system's resolvers (`223.5.5.5`, `180.184.1.1` when unreadable). v2.6.4
    writes the TUN adapter's `NameServer` on Windows and `/etc/resolver/<zone>` on macOS and leaves
    Linux alone; v2.7.1 sets systemd-resolved over D-Bus on Linux and NRPT rules on Windows (read
    from the v2.6.4 and v2.7.1 sources, 2026-11-30).
  - `accept_dns = false` only keeps it from starting: hostnames and addresses still travel with the
    routes, and `node`, `-v peer` and `route` carry the same data (MyGo DNS relies on this,
    [dns.md](dns.md)). A route's virtual IPv6 is `route.ipv6_addr` in `-v peer` (`null` in v2.6.4,
    omitted in v2.7 when there is none). EasyTier mini is built without MagicDNS.
- Exit nodes (v2.6.4 source, `peers/peer_manager.rs`, `instance/proxy_cidrs_monitor.rs`,
  `common/ifcfg/{windows,darwin,netlink}.rs`, `proto/common.proto`):
  - `exit_nodes` only forwards non-local traffic that has already entered the TUN device (or VPN
    portal / SOCKS5); EasyTier itself never installs OS default routes for `exit_nodes`.
  - Adding `routes = ["0.0.0.0/0"]` still fails on desktop OSes without manual intervention because
    EasyTier hardcodes metric `9000` on Windows and priority `65535` on Linux, collides with the
    existing `default` route on macOS, and disables peer-advertised `proxy_cidrs`. In privileged TUN
    mode, this application instead manages split default routes (`0.0.0.0/1` and `128.0.0.0/1`)
    paired with `/32` physical-gateway bypass routes for underlay peers (`internal/exitroute`).
  - `PeerFeatureFlag` does not advertise `[flags] enable_exit_node`, so CLI peer queries show
    whether an exit peer is online and reachable, while end-to-end forwarding requires an explicit
    user-triggered probe (`network.exit-test`).
  - **IPv6 exit forwarding is not supported by EasyTier's built-in NAT (v2.6.4 source & live test,
    2026-12-08; upstream issue #2464):** although `peers/peer_manager.rs` contains an IPv6
    `exit_nodes` lookup path, EasyTier's built-in `gateway/{tcp,udp,icmp}_proxy.rs` and
    `gateway/socks5.rs` drop every non-IPv4 packet (`TcpSocket::new_v4()` / `ipv4.get_version() != 4`).
    Consequently `internal/exitroute` installs IPv4 split defaults (`0.0.0.0/1` and `128.0.0.0/1`)
    only and reports `IPv6Bypassed` when the computer has an IPv6 default route.

- Fusion userspace projection (verified live on Windows 11 ARM64 with `easytier-core.exe` v2.6.4,
  2026-12-08):
  - Setting `flags.no_tun = true`, `flags.use_smoltcp = true`, `flags.accept_dns = false`, and
    `socks5_proxy = "socks5://127.0.0.1:<port>"` in the runtime-projected TOML passes
    `--check-config` and lets `netmux` dial arbitrary virtual peers and `exit_nodes` internet
    destinations over TCP through EasyTier's internal SOCKS5 server (saved documents stay untouched).
    Note that EasyTier's built-in SOCKS5 server supports TCP CONNECT only (UDP ASSOCIATE is not
    implemented upstream; `netmux.TUNBridge` transparently bridges UDP port-53 DNS queries over
    RFC 1035 TCP port-53 for TCP-only exit backends), and EasyTier mini does not support
    `socks5_proxy` (remaining receive-only in Fusion mode).
  - Under `--no-tun` + `--use-smoltcp`, `easytier-core` v2.6.4 natively forwards inbound TCP
    connections arriving on its virtual IP to `127.0.0.1:<port>` without any `port_forward` rule
    (verified live via `10.126.126.2:29201` → `127.0.0.1:29201`), so `samehost.Server` on
    `127.0.0.1:25880` is reachable by peers on `no_tun` EasyTier nodes.
  - **SOCKS5 half-close FD leak (upstream issue #2930):** EasyTier's SOCKS5 server uses
    `tokio::io::copy_bidirectional` without a half-close or idle timeout, so sockets can remain in
    `CLOSE-WAIT`/`FIN-WAIT-2` if a remote peer never replies with `FIN`, eventually exhausting
    `RLIMIT_NOFILE` (`EMFILE`, starving the RPC portal — especially under macOS launchd's default
    256-FD limit). To prevent this, `supervisor.RaiseFileLimit` raises the inherited `RLIMIT_NOFILE`
    limit at daemon startup and `netmux` (`relayTCP`) bounds post-`FIN` idle drain to 5 s before
    fully closing the loopback SOCKS5 socket. This includes a blocked reverse write to a client
    that stopped reading. Progress refreshes the per-connection deadline.

## Android library (v2.7.1)

`easytier-contrib/easytier-ffi` built for `aarch64-linux-android` from `android_bundled` (`v2.7.1`)
is the engine on Android. Verified on an arm64 Android 16 emulator (first with `v2.6.4` on
2026-12-04; `v2.7.1` keeps the identical C ABI symbols and JSON fields, with quoted 64-bit counters
and enum names handled by `coreadapter`):

- C functions: `run_network_instance` (a TOML document), `set_tun_fd`, `collect_network_infos`,
  `retain_network_instance`, `get_error_msg` and `free_string`. The release build is about
  21.5 MB.
- An `AF_UNIX` socketpair end works as the TUN, both `SOCK_DGRAM` and `SOCK_SEQPACKET`: one IP
  packet per datagram, no packet-information header. EasyTier makes the fd non-blocking and
  never closes it. The caller owns it until `retain_network_instance` confirms removal. A
  failed stop keeps the instance registered and its descriptor open for a later retry.
- The packaged Android ARM64 library identifies itself as `2.7.1-0d9c52b1`.
  `collect_network_infos` returns the number written, silently truncating at capacity. Free
  all native strings and retry with more space on a full buffer. Treat an oversized result as
  a collection error so the supervisor never infers an exit from a partial snapshot.
- **Attach the fd only after the instance has started.** The fd is set up as soon as it
  arrives, but `Instance::run` replaces the NIC context with a packet sink once its listeners and
  peer manager are up; an fd attached before that is dropped silently: `TunDeviceReady` is still
  reported and nothing is read. The instance's `my_node_info` appears in `collect_network_infos`
  only after `run` returns, so that is the signal. `set_tun_fd` may be called again; each call
  replaces the NIC context.
- Attached after start-up: 50 of 50 ICMP echoes with 1,400-byte packets, about 0.9 ms round
  trip, with both socket types; attached right after `run_network_instance`: none.
- The library never initializes EasyTier's logging and discards the result of setting up the
  fd; failures surface only as a `TunDeviceError` event. `dev_name` stays empty; the ready event
  names the device `tunfd_<fd>`.
- `collect_network_infos` returns, per instance, JSON with `running`, `error_msg`, `dev_name`,
  `my_node_info`, `events` (newest first, as JSON strings), `routes`, `peers`,
  `peer_route_pairs` and `foreign_network_summary`; IPv4 addresses are 32-bit integers
  (`{"addr": 177211649}` is `10.144.9.1`).

## Privileges

- TUN needs CAP_NET_ADMIN (Linux), root (macOS, `utun`) or administrator rights with `wintun.dll`
  (Windows). `no_tun = true` needs none: the node is reachable through its virtual IP and can act as
  a subnet proxy, but cannot open connections to other nodes.
- The official EasyTier GUI elevates itself as a whole (pkexec, AuthorizationExecuteWithPrivileges,
  UAC) and runs the core in-process. This application keeps the GUI unprivileged
  ([run-modes.md](run-modes.md)).
