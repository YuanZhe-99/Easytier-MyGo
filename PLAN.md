# PLAN: multiple engines, Tailscale accounts and one MyGo DNS

The app grows from an EasyTier client into the manager of every network on the computer:
EasyTier, EasyTier mini and Tailscale, several networks and several Tailscale accounts online at
once, one system DNS owned by MyGo, one certificate manager, and later cross-network path choice
and an Android build with a single VPN. The cores stay network engines; profiles, accounts, DNS,
certificates, device identity, routes and policy belong to the daemon.

Source: the maintainer's specification "EasyTier-MyGo 多内核、多账户与统一网络管理扩展规划"
(2026-11-30). Every requirement below comes from it; items that cannot ship in their phase keep
an interface and an acceptance criterion here instead of being dropped.

## Releases

Decided by the maintainer on 2026-11-30:

| Release | Phases | State |
|---|---|---|
| v0.3.5 | Phase 0 and Phase 1, tested | done (MyGo DNS, `doc/en-us/dns.md`) |
| v0.4.0 | Phases 2, 3 and 4, tested | next |
| v0.5.0 | Phase 5, tested | |

## Ground rules

- Extend what exists: MyGo native views, the network list, cards, peer list, charts, settings,
  tray, the helper, the local API, `internal/supervisor`, health recovery, apply rollback, signed
  updates, lossless TOML and the installers. No WebView, no second daemon or API beside the
  current ones.
- Do not fork or patch EasyTier or Tailscale; use their supported interfaces. Embedding deeper
  needs its own written case first.
- One owner of system DNS (MyGo, `internal/dnsmanager`). Each profile keeps its own identity,
  credentials, config and state; no profile reaches another network's resources implicitly.
- Each phase runs, tests and rolls back on its own. Docs (en-us and zh-cn), the INDEX rows and
  the ARB catalogs change with the code.

## Behavior-contract decisions

1. **Core updates (decided 2026-11-30, for v0.4.0).** EasyTier and Tailscale cores may check,
   download, verify, install and roll back on their own, but only when the user turns that on,
   separately for each engine, with a per-engine channel (stable or pre-release). Off by default,
   the app checks and notifies. AGENTS.md "Cores. Never download automatically" and the docs
   change with that code.
2. **EasyTier DNS off by runtime projection (decided, shipped in 0.3.5).**
3. **Privileged DNS without new prompts (shipped in 0.3.5,** AGENTS.md "MyGo DNS"); routes of
   several engines in v0.4.0 follow the same rule.
4. **Local API version.** 0.3.5 only added fields and requests (still version 2). v0.4.0 adds an
   engine kind to `NetworkStatus`; a field changing meaning bumps `ProtocolVersion`.
5. **Tailscale code and binaries** are BSD-3-Clause (compatible with GPL-3.0). No published
   trademark guideline: use the name only to say what is supported, no logo, and a "not
   affiliated with Tailscale Inc." line in About and `packaging.md`.

## Phase 0 findings (2026-11-30, from source and live runs)

EasyTier (v2.6.4, v2.7.1): `accept_dns` only starts EasyTier's own resolver; hostnames and
addresses travel regardless, so MyGo DNS builds every record from `node` and `-v peer`
(recorded in `easytier-upstream.md`). Android JNI: `setTunFd(instance, fd)` and several
instances per process; v2.7.1 merges their routes for one `VpnService` TUN.

Tailscale (latest stable v1.104.7):

- **Instances.** `tailscaled --socket --statedir --tun <name>|userspace-networking --port
  --socks5-server --outbound-http-proxy-listen --no-logs-no-support`. Linux: two TUN instances
  conflict (routing table 52, rule priorities 5210–5270, fwmarks and iptables chains are fixed,
  and startup `router.CleanUp` touches the other's state), so **one TUN instance plus any number
  of userspace instances**. Windows: `tailscaled.exe` runs in the foreground as a child of our
  service; `--socket` must be a pipe under `\\.\pipe\ProtectedPrefix\Administrators\`; each TUN
  instance needs its own Wintun name and `wintun.dll`; NRPT/firewall interplay still to check;
  only installers are published, so the binaries come from the MSI or a build. macOS: no
  official standalone `tailscaled`; build from source (BSD-3) or support userspace only.
- **Releases.** `https://pkgs.tailscale.com/{stable,unstable}/?mode=json`; every file has
  `.sha256` and `.sig` (ed25519 over `blake2s-256(file) || len`, keys in `distsign.pub` signed
  by roots embedded in `clientupdate/distsign/roots`).
- **LocalAPI.** HTTP/1.1 + JSON over the socket (`/localapi/v0/...`, header `Tailscale-Cap`):
  `status`, `login-interactive` (URL arrives as `Notify.BrowseToURL` on `watch-ipn-bus`),
  `start` (`ipn.Options{AuthKey, UpdatePrefs}`), `prefs` (`CorpDNS`, `WantRunning`,
  `ControlURL`, `AutoUpdate`), `logout`, `dns-config` (raw tailnet DNS config: resolvers, split
  routes, ExtraRecords; 503 before the first netmap), `dns-query`, `cert-domains`,
  `cert/<domain>?type=pair&min_validity=`. A thin client is realistic; importing
  `tailscale.com` pulls about 550 modules and forces `go 1.27.4`. Decision for v0.4.0: thin
  client with the needed structs copied under their BSD notice, pinned to tested core versions.
- **DNS.** With `CorpDNS=false` Quad100 still answers MagicDNS names and ExtraRecords, and
  `dns-config` still returns the tailnet's config, so MyGo DNS serves `*.ts.net` per instance.
- **Updates.** Disable per managed instance with `AutoUpdate{Check:false, Apply:false}` (set
  explicitly, else the tailnet default is written in); state is a JSON key→bytes store with no
  documented downgrade guarantee: back it up before an upgrade, roll back the binary only.
- **Certificates.** Need MagicDNS and HTTPS enabled in the admin console; Let's Encrypt, 90
  days, CT-logged, rate-limited (`RateLimitRetryAfter`).
- **tsnet.** Several userspace nodes in one process are possible but lose per-process isolation
  and link all of Tailscale into the daemon; keep separate `tailscaled` processes.

OS split DNS: implemented and verified for Linux (systemd-resolved) and Windows (NRPT); macOS
`/etc/resolver` implemented, not yet run on a Mac.

## Phase 1 left for later

- macOS real run of MyGo DNS (`/etc/resolver`, `scutil`), the full helper on Windows, Linux
  without systemd-resolved (now reported as not supported).
- A multi-network acceptance run with two EasyTier networks and a mini copy at once on one
  computer (covered by tests and a one-network real run so far).

## Phase 2: Tailscale engine, sign-in and accounts (v0.4.0)

- [ ] Engine model: `profiles.Profile.Engine` (`easytier` for existing entries), the supervisor
  observing through an engine adapter (`coreadapter` for EasyTier, a new `tailscaleadapter`
  over the LocalAPI), `health` components per engine.
- [ ] `tailscaled` supervised per profile with its own socket, state directory, TUN name or
  userspace mode and port; never sharing a `tailscaled.state`; never taking over a third-party
  instance (a read-only view of a system install may be offered).
- [ ] Core manager for Tailscale: versions, tested labels, verified downloads, check, update,
  pin, roll back; stable channel by default, pre-release opt-in; notify by default, unattended
  install only when switched on (decision 1, which also gives EasyTier the same per-engine
  switch and channel); one shared binary, instances restarted one at a time; state backed up
  before an upgrade and limits of downgrades stated; the native updater stays off for managed
  instances and untouched for a system install. Android updates come with the APK.
- [ ] Sign-in: auth URL (copy, wait), open in browser (reopen while pending), auth key (never
  logged, persisted in plain text, or put into snapshots or errors); expiry, pending approval,
  failure, cancel, log out, re-authenticate, reconnect; optional custom control server
  (Headscale) after a compatibility and safety review.
- [ ] Several accounts and tailnets online at once; one chosen instance uses the system TUN,
  others run in userspace with a proxy, labelled "proxy / app connections only"; a default
  account; tailnet ACLs never bypassed.
- [ ] `CorpDNS=false`; each tailnet's names, ExtraRecords, split DNS and global nameservers
  into `dnsmanager` as their own sources; the OS never depends on `100.100.100.100`.
- [ ] Cards and peer lists shared with EasyTier: engine badge (EasyTier / mini / Tailscale),
  account and tailnet, auth state, addresses, run mode, traffic, peer count; Tailscale peers
  with direct / DERP / peer relay, subnet routes, exit node, version. No invented NAT type,
  cost or loss. An accounts page.
- Acceptance: several tailnets stay signed in and connected in parallel; no socket, state or
  TUN clashes; DNS per tailnet does not mix; network loss loses no account; default route not
  overwritten; an update verifies its assets and a simulated failure restores the old binary
  and the identities.

## Phase 3: certificates and route coordination (v0.4.0)

- [ ] Certificate sources in `internal/certmanager`: the private CA as today, Tailscale
  Let's Encrypt for the profile's own `*.ts.net` names; owner profile, issuer, SANs, expiry,
  errors, renewal with bounded backoff; CT notice; existing approvals and output rules
  unchanged; never using another account's certificate.
- [ ] Cross-engine coordination of default routes, exit nodes, subnet routes and underlay
  bypass (`exitroute.Lease` across engines); overlap detection (EasyTier, tailnets, LAN),
  warning or refusing transparent access.
- Acceptance: private-CA and Tailscale certificates issue and renew from one page; permission
  tests pass; switching or stopping networks leaves no wrong DNS or routes.

## Phase 4: one device across networks, path choice (v0.4.0)

- [ ] App device ID and key; explicit, verifiable proof that endpoints on several networks are
  one MyGo device; user confirm, unlink, correct; never merged by hostname, vendor or IP.
- [ ] Path scoring (RTT, loss, direct or relay, failures, metering, preference) with
  hysteresis and manual lock; `<host>.mygo.internal` answers the preferred address for new
  connections (note: such a name must not collide with a network label in the same zone);
  failover for new connections with recorded reasons; no bridging across networks or ACLs.
- [ ] Experimental, off by default: moving existing connections and multipath aggregation
  (proxy, MPTCP, QUIC multipath); never calling ECMP aggregation.

## Phase 5: Android, one VPN (v0.5.0)

- [ ] `VpnService` with one TUN, a packet dispatcher for several EasyTier and Tailscale
  engines, `protect()` for underlay sockets, MyGo DNS inside the VPN, overlap handling.
- [ ] Foreground service, Always-on VPN, `onRevoke`, Doze, network changes, metered and Wi-Fi-only
  policies, event-driven checks; measured battery and data use.
- [ ] Native Android UI in the app's visual language, sharing the backend model.

## Next step

Release v0.3.5 when the maintainer confirms the push; then Phase 2.
