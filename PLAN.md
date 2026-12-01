# PLAN: multiple engines, Tailscale accounts and one MyGo DNS

The app grows from an EasyTier client into the manager of every network on the computer:
EasyTier, EasyTier mini and Tailscale, several networks and several Tailscale accounts online at
once, one system DNS owned by MyGo, one certificate manager, and later cross-network path choice
and an Android build with a single VPN. The cores stay network engines; profiles, accounts, DNS,
certificates, device identity, routes and policy belong to the daemon.

Source: the maintainer's specification "EasyTier-MyGo 多内核、多账户与统一网络管理扩展规划"
(2026-11-30). Every requirement below comes from it; items that cannot ship in their phase keep
an interface and an acceptance criterion here instead of being dropped.

## Ground rules

- Extend what exists: MyGo native views, the network list, cards, peer list, charts, settings,
  tray, the helper, the local API, `internal/supervisor`, health recovery, apply rollback, signed
  updates, lossless TOML and the installers. No WebView, no second daemon or API beside the
  current ones.
- Do not fork or patch EasyTier or Tailscale; use their supported interfaces. Embedding deeper
  needs its own written case first.
- One owner of system DNS (MyGo). Each profile keeps its own identity, credentials, config and
  state; no profile reaches another network's resources implicitly.
- Each phase runs, tests and rolls back on its own. Docs (en-us and zh-cn), the INDEX rows and
  the ARB catalogs change with the code.

## Behavior-contract changes (AGENTS.md)

Decided by the maintainer on 2026-11-30: 1 and 2. Still open: 3–5.

1. **Core updates (decided).** EasyTier and Tailscale cores may check, download, verify,
   install and roll back on their own, but only when the user turns that on, separately for each
   engine, with a per-engine channel (stable or pre-release). Off by default, the app checks and
   notifies. AGENTS.md "Cores. Never download automatically" and the docs change with the code.
2. **EasyTier DNS off by runtime projection (decided).** While MyGo DNS is on, the frozen copy
   the core starts with gets `accept_dns = false`; the user's document stays untouched and the
   editor says why. "Frozen copy of the saved revision" becomes "the saved revision plus the
   documented projections".
3. **New privileged actions without new prompts.** The helper changes system DNS (and later
   routes for several engines) for the operator. No-privilege mode never claims a system DNS
   change.
4. **`internal/localapi` version.** `NetworkStatus.MagicDNSZone` changes meaning (the core's zone
   versus MyGo names) and an engine kind is added: bump `ProtocolVersion` to 3.
5. **New dependency and licence.** Tailscale's Go client (`tailscale.com`, BSD-3-Clause) and
   Tailscale binaries (BSD-3-Clause, trademark rules for the name and logo) next to the GPL-3.0
   app and LGPL-3.0 EasyTier binaries.

## Phase 0: inventory and design

Deliverable: a written interface and migration design (kept here until it becomes docs), a
compatibility matrix, a risk list and task lists for the next phases.

EasyTier-only points found so far:

- `configdoc.Summary.MagicDNSZone` / `configdoc.MagicDNSZone` (`accept_dns`, `tld_dns_zone`),
  `configdoc` compat table (`accept_dns` ignored by mini), `configdoc/edit.go` flag defaults.
- `localapi.NetworkStatus.MagicDNSZone`, filled in `daemon/api.go`.
- `daemon/certs.go` `certNames`: `<host>.<zone>` comes from the saved document's zone.
- `gui/peername.go` `magicDNSName`, `gui/network.go` peer rows, `gui/edit.go` and `gui/mini.go`
  `accept_dns` rows.
- `supervisor.Config` (`CoreBin`, `CLIBin`, `RPC`, `Mini`), `Worker` built on
  `coreadapter.CLI` and `configdoc.Summary`; `profiles.Profile` has no engine kind;
  `cores.Manager` reads EasyTier releases only; `health.KindCore`/`KindInstance`;
  `exitroute.Lease` assumes EasyTier networks only.

Design tasks:

- [ ] Minimal cross-engine model: `Profile` (engine kind, account), `Engine` (start, stop,
  status, peers, check config), `Peer`, `Endpoint`, DNS records, certificate source. Existing
  `profiles.json` entries read as engine `easytier` (mini stays `Mini`); no migration rewrites
  user documents.
- [ ] Supervisor split: lifecycle, recovery and apply stay shared; observation goes through an
  engine adapter (`coreadapter` for EasyTier, a new `tailscaleadapter`).
- [ ] New packages (names may change): `dnsmanager` (registry, resolver, forwarder, system
  adapters), `tailscaleadapter`, `deviceidentity`, `routing`, later an Android bridge.

Upstream questions to answer with evidence (source, live run or prototype):

1. EasyTier with `accept_dns = false`: do `node`/`peer`/`route` still carry every hostname and
   address MyGo needs (2.6.4, 2.7.x, mini)?
2. Tailscale LocalAPI: what it returns for MagicDNS, `DNSConfig`, ExtraRecords, split DNS,
   IPv6, routes, certificates and login state; whether `QueryDNS` answers records the peer list
   cannot rebuild.
3. `tailscaled` several instances per OS: `--socket`, `--statedir`, `--tun` name or
   `userspace-networking`, `--port`; Windows service and named-pipe constraints, macOS system
   extension constraints; detection of a system Tailscale already installed.
4. Overlapping `100.64.0.0/10` across tailnets: what userspace instances (SOCKS / HTTP proxy,
   `tsnet`) cover and what needs a MyGo TUN.
5. System DNS split routing: Linux `systemd-resolved` (`~domain`), NetworkManager, plain
   `resolv.conf`; Windows NRPT and programs that bypass the DNS Client; macOS
   `/etc/resolver` and supplemental match domains.
6. Tailscale release assets per OS, checksums or signatures, update and state-format
   compatibility, and how `tailscale update` / `--auto-update` interact with a MyGo-managed
   binary.
7. Android: EasyTier JNI/FFI and `setTunFd`, the Tailscale Android engine, one TUN shared by
   several engines.
8. Certificates: `CertDomains`, `CertPair`, rate limits, CT exposure.
9. `exitroute` with several engines' default routes and subnet routes.
10. Installer, signed self-update, authorization and release-build changes for new components.
11. Record-level override of `*.et.net` with pass-through of public `.et.net` names, and SAN
    migration of existing private-CA jobs.

## Phase 1: one MyGo DNS for every EasyTier network (first delivery)

- [ ] `dnsmanager.Registry`: records with source, network, account, device, address, name, TTL,
  update time, priority; fed by each running EasyTier network's peers and routes; mini included.
- [ ] Resolver: A, AAAA, PTR and aliases for registered names, bounded cache and negative cache,
  no leaks of private names upstream, rebinding protection.
- [ ] Conditional forwarder: longest-suffix rules to split-DNS, LAN and normal upstreams; no
  recursion into itself; the cores' control servers stay resolvable.
- [ ] Names: `<host>.<network>.mygo.internal` per network (stable, unique labels; collisions
  shown, never merged); legacy `<host>.et.net` only for networks that had MagicDNS on, as
  record-level overrides; unknown `.et.net` names forwarded normally, never NXDOMAIN for the
  zone. New networks default to `*.mygo.internal`; an ambiguous legacy name keeps its old
  network or asks.
- [ ] EasyTier no longer touches system DNS while MyGo DNS is on (decision 2); `accept_dns` and
  MyGo's MagicDNS become separate settings.
- [ ] System DNS adapters, in the helper: Linux `systemd-resolved` first, then Windows NRPT,
  then macOS resolver files. Idempotent, snapshot before change, restore on stop, crash,
  uninstall and mode switch, orphan cleanup, never touching settings MyGo did not write.
  "MyGo MagicDNS" and "handle all DNS" are separate switches; normal names keep the system's
  behavior by default.
- [ ] Certificates: jobs keep their old SANs; offer adding the new names (with the job's
  existing approval rules); `certNames` follows MyGo names instead of the document zone.
- [ ] GUI: peer rows keep copy address / copy name; a DNS page under Settings with names,
  aliases, duplicates, conflicts, upstream rules and the rule that answered a query.
- Acceptance: two EasyTier networks resolve all their peers at once; same names do not mix;
  internet and LAN DNS unaffected; stopping, killing or uninstalling restores what MyGo changed;
  mini peers resolve; an existing `https://nas.et.net` keeps resolving and verifying its
  certificate while `www.et.net`-style public names still resolve upstream. Linux first, then
  Windows and macOS. Real takeover tests may run in WSL Debian (`systemd-resolved`) and on the
  development Windows machine (NRPT), each with a snapshot taken first and restored after.

## Phase 2: Tailscale engine, sign-in and accounts

- [ ] `tailscaled` supervised per profile with its own socket, state directory, TUN name or
  userspace mode and port; never sharing a `tailscaled.state`; never taking over a third-party
  instance (a read-only view of a system install may be offered).
- [ ] Core manager for Tailscale: versions, tested labels, verified downloads, check, update,
  pin, roll back; stable channel by default, pre-release opt-in; notify by default, unattended
  install only when switched on (decision 1, which also gives EasyTier the same per-engine
  switch and channel); one shared binary, instances restarted one at a
  time; state backed up before an upgrade and limits of downgrades stated; the native updater
  stays off for managed instances and untouched for a system install. Android updates come with
  the APK.
- [ ] Sign-in: auth URL (copy, wait), open in browser (reopen while pending), auth key (never
  logged, persisted in plain text, or put into snapshots or errors); expiry, pending approval,
  failure, cancel, log out, re-authenticate, reconnect; optional custom control server
  (Headscale) after a compatibility and safety review.
- [ ] Several accounts and tailnets online at once; one chosen instance uses the system TUN,
  others run in userspace with a proxy, labelled "proxy / app connections only"; a default
  account; tailnet ACLs never bypassed.
- [ ] `--accept-dns=false`; `*.ts.net` names, ExtraRecords, split DNS and global nameservers
  into the Phase 1 registry per tailnet; the OS never depends on `100.100.100.100`.
- [ ] Cards and peer lists shared with EasyTier: engine badge (EasyTier / mini / Tailscale),
  account and tailnet, auth state, addresses, run mode, traffic, peer count; Tailscale peers
  with direct / DERP / peer relay, subnet routes, exit node, version. No invented NAT type,
  cost or loss. An accounts page.
- Acceptance: several tailnets stay signed in and connected in parallel; no socket, state or
  TUN clashes; DNS per tailnet does not mix; network loss loses no account; default route not
  overwritten; an update verifies its assets and a simulated failure restores the old binary
  and the identities.

## Phase 3: certificates and route coordination

- [ ] Certificate sources in `internal/certmanager`: the private CA as today, Tailscale
  Let's Encrypt for the profile's own `*.ts.net` names; owner profile, issuer, SANs, expiry,
  errors, renewal with bounded backoff; CT notice; existing approvals and output rules
  unchanged; never using another account's certificate.
- [ ] Cross-engine coordination of default routes, exit nodes, subnet routes and underlay
  bypass; overlap detection (EasyTier, tailnets, LAN), warning or refusing transparent access.
- Acceptance: private-CA and Tailscale certificates issue and renew from one page; permission
  tests pass; switching or stopping networks leaves no wrong DNS or routes.

## Phase 4: one device across networks, path choice

- [ ] App device ID and key; explicit, verifiable proof that endpoints on several networks are
  one MyGo device; user confirm, unlink, correct; never merged by hostname, vendor or IP.
- [ ] Path scoring (RTT, loss, direct or relay, failures, metering, preference) with
  hysteresis and manual lock; `<host>.mygo.internal` answers the preferred address for new
  connections; failover for new connections with recorded reasons; no bridging across
  networks or ACLs.
- [ ] Experimental, off by default: moving existing connections and multipath aggregation
  (proxy, MPTCP, QUIC multipath); never calling ECMP aggregation.

## Phase 5: Android, one VPN

- [ ] `VpnService` with one TUN, a packet dispatcher for several EasyTier and Tailscale
  engines, `protect()` for underlay sockets, MyGo DNS inside the VPN, overlap handling.
- [ ] Foreground service, Always-on VPN, `onRevoke`, Doze, network changes, metered and Wi-Fi-only
  policies, event-driven checks; measured battery and data use.
- [ ] Native Android UI in the app's visual language, sharing the backend model.

## Next step

Answer decisions 3–5, then Phase 0's upstream questions 1, 2, 3 and 5 (the ones Phase 1 and 2
depend on), then Phase 1 on Linux.
