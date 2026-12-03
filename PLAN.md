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

### Phase 2 design decisions (decided by the maintainer on 2026-12-02)

From the Tailscale v1.104.7 source and release list:

- **D1 binaries.** Linux: the official tgz. Windows: the official MSI, verified (`.sha256`,
  `.sig`) and then unpacked with `msiexec /a` (extract only) for `tailscaled.exe`,
  `tailscale.exe` and `wintun.dll`. macOS: pkgs.tailscale.com ships only the GUI app with its
  system extension (one per Mac, no standalone `tailscaled`), so release CI builds
  `tailscaled`/`tailscale` from the pinned tag (`go mod download`, checked by sum.golang.org),
  signs and notarizes them and signs them with `bundlesig`; labelled "MyGo build". Never bundled;
  installed from the core manager (or by unattended update, D6).
- **D2 run modes.** Userspace instances need no privileges anywhere: Linux and macOS
  `--tun=userspace-networking`; Windows also `--windows-mode=dev` with our own pipe name, which
  restricts the pipe to the daemon's own account (the default mode opens it to every local user,
  so the helper uses dev mode too, under `\\.\pipe\ProtectedPrefix\Administrators\`). The
  system-TUN instance runs only in the helper, at most one per computer. Sockets live in 0700
  directories. (Windows userspace verified in M2.4; it also needs unattended mode, see
  tailscale-upstream.md.)
- **D3 device identity (`tailscaled.state`) is never lost.** It is the machine and node keys that
  keep a headless computer online. Persistent 0700/0600 directory per profile; one instance per
  state directory (lock); `--encrypt-state=false` and `--hardware-attestation=false` so a TPM
  reset or a restore cannot invalidate it; backups after sign-in, after key changes and before
  core upgrades (last 5); a state tailscaled cannot read is restored from the newest backup
  (bounded), never silently replaced by a new identity; only deleting the network or logging out
  removes it, each with a warning (`helper uninstall --purge` keeps it: M2.4); a run-mode switch moves (never
  copies) the state between the two daemons over the authorized socket (AGENTS.md "Secrets never
  travel" gains this exception). As built in M2.4: the source deletes its copy once the target
  has written and backed it up, not after the target runs it, because a Follow GUI helper runs
  nothing until the GUI attaches after the switch.
  The UI shows key expiry and recommends disabling it (or tagged, non-ephemeral keys) for
  headless computers. Tailscale's sign-in auth key is used once and never stored.
- **D4 accounts.** One profile = one `tailscaled` = one node identity; tailscaled's own profile
  switching is never used. The accounts page aggregates profiles; the default account is the
  instance holding the system TUN.
- **D5 DNS.** `CorpDNS=false` drops split DNS and global resolvers inside tailscaled, so:
  userspace instances run with `CorpDNS=true` (userspace mode creates no OS DNS configurator)
  and MyGo DNS sends their MagicDNS and split suffixes to that instance's LocalAPI `dns-query`;
  the TUN instance keeps `CorpDNS=false` and MyGo DNS answers names and ExtraRecords from
  `dns-config`, forwarding split suffixes to their resolvers (DoH support added to the
  forwarder). An expired node's names go away at once. A tailnet's global resolvers are off by
  default, and one tailnet may be chosen for all other names; when the chosen exit node (D7) is a
  tailnet node, other names go through its DNS proxy. Two tailnets claiming one suffix is a
  conflict; user rules win. Search domains are shown, not applied.
- **D6 core updates.** Per engine: channel (stable or pre-release) and an unattended-install
  switch, off by default. Unattended install takes the newest release of the channel, untested
  ones labelled, confirms each restarted instance and rolls back binary and state backup on
  failure. `tools/deps check` reports Tailscale too and `tools/deps update` pins its latest
  stable release (maintainer, 2026-12-02: Tailscale is updated, not held back).
- **D7 one exit node for the whole computer.** An exit-node page lists every candidate of every
  running network: Tailscale peers with `ExitNodeOption` (only the TUN instance's are
  selectable; userspace ones serve their proxy only), EasyTier online peers (EasyTier does not
  advertise exit capability: "capability unknown", checked by the exit test) and each EasyTier
  document's `exit_nodes` list as a failover entry. The choice lives in `<state>/exit.json`,
  never in a document: Tailscale through `ExitNodeID`, EasyTier through the started copy
  (`exit_nodes` removed from the others, the chosen node only in the chosen one). Cross-engine
  `exitroute.Lease` enforces it. Migration: exactly one network with `exit_nodes` and auto
  route becomes the choice; several leave it unset with a notice. "Allow LAN access" is a page
  option; acting as an exit stays per network. `accept_routes` is off by default.
- **D8 system Tailscale installs** are detected, never taken over; while one runs with a TUN,
  our TUN instance is refused (its start-up cleanup would break it); userspace ones still run.
- **D9 custom control servers (Headscale)** are an advanced option: HTTPS only (loopback
  excepted), a trust warning, the control host on the card; no Let's Encrypt certificates there;
  pushed DNS can never cover `mygo.internal`.

### Phase 2 milestones (each runs, tests and rolls back on its own)

- [ ] M2.4 leftovers (TUN in the helper and identities moved both ways ran on WSL, 2026-12-03):
  TUN on Windows (a signed local 0.3.9 test build, not released, lets the maintainer's own
  helper update itself without a prompt; Tailscale's app must be quit for the test).
  Decided (maintainer, 2026-12-03: "do not delete my identity"): `helper uninstall --purge`
  must keep Tailscale identities (`<state>/identities/`) and say where they stay; today it
  removes the whole state directory with them. Change it, with a test.
- [ ] M2.5 leftovers (built and unit-tested, not yet run for real): signing in with an auth key,
  a tailnet that requires device approval. A Headscale server cannot be tested (the maintainer
  has none). "No Let's Encrypt certificates on a custom control server" is built (M3.1).
- [ ] M2.6 leftovers (the helper answering a TUN network's names and DNS-over-HTTPS through an
  exit node ran on WSL): system routing of tailnet suffixes (needs systemd-resolved or Windows),
  and `tailnet_upstream` (needs a tailnet with global DNS servers).
- [ ] M2.7 leftovers (routing and DNS through a Tailscale exit node ran in the WSL helper): an
  EasyTier exit node (needs a peer on another machine offering one) and switching between
  engines.
- [ ] M2.8 leftovers (every view renders in all languages and both themes in `TestViewsRender`,
  screenshots reviewed; the maintainer connected a Tailscale network in the 0.3.9 test build on
  Windows): driving the running app against a live daemon — Add network with the
  Tailscale download, sign-in by browser and by auth key, sign-out, the exit-node page choosing
  and clearing.
- [ ] M2.9 leftovers (success and rollback ran on a scratch WSL daemon for both engines;
  EasyTier's unattended update ran in the WSL helper): Tailscale's inside the helper.
- [ ] Open decision: new EasyTier networks get no device name of MyGo's, so the core picks
  `tun0`…; give them an `etm` name by default? (It would rename the device of existing networks,
  which firewall rules may name.)
- Test nodes (git-ignored scripts; `up` rebuilds and restarts on the same identities): WSL
  `mygo-test` (tailnet A) and `mygo-test-b` (tailnet B) in `.dev/ts-dev.sh`'s daemon
  (`.dev/m210.sh`); Windows `mygo-win-a` and `mygo-win-b` in `.dev/m210-win.ps1`'s daemon
  (`%USERPROFILE%\mygo-m210`). Do not sign them out until all testing is done (maintainer's
  request, 2026-12-02).

### Phase 2 requirements

- [ ] A read-only view of a system Tailscale install (optional).
- [ ] Core manager for Tailscale, what is left after M2.3, M2.4 and M2.9 (channels, notify by
  default and unattended install per engine are done): the limits of downgrades stated in the
  interface (an older tailscaled may not read a newer identity; a rollback restores the backup
  taken before the change). Android updates come with the APK.
- [ ] Sign-in: auth URL (copy, wait), open in browser (reopen while pending), auth key (never
  logged, persisted in plain text, or put into snapshots or errors); expiry, pending approval,
  failure, cancel, log out, re-authenticate, reconnect; optional custom control server
  (Headscale) after a compatibility and safety review.
- [ ] Several accounts and tailnets online at once; one chosen instance uses the system TUN,
  others run in userspace with a proxy, labelled "proxy / app connections only"; a default
  account; tailnet ACLs never bypassed.
- [ ] Cards and peer lists shared with EasyTier: engine badge (EasyTier / mini / Tailscale),
  account and tailnet, auth state, addresses, run mode, traffic, peer count; Tailscale peers
  with direct / DERP / peer relay, subnet routes, exit node, version. No invented NAT type,
  cost or loss. An accounts page.
- Acceptance: several tailnets stay signed in and connected in parallel; no socket, state or
  TUN clashes; DNS per tailnet does not mix; network loss loses no account; default route not
  overwritten; an update verifies its assets and a simulated failure restores the old binary
  and the identities. Met in userspace on WSL and Windows (M2.10, 2026-12-03; killed processes
  and a daemon restart, not a real loss of the network) and with TUN in the WSL helper (one per
  computer enforced, the main routing table untouched). Still to run: TUN on Windows and a real
  network loss.

## Phase 3: certificates and route coordination (v0.4.0)

- [ ] M3.1 leftovers (built and unit-tested, 2026-12-03: job `issuer` `tailscale`,
  `tailscaleadapter.Client.CertPair`, `tailscale.cert_domain` in the status, refusal of EasyTier
  networks and custom control servers, renewal following tailscaled, bounded retries,
  `cert job-set -issuer tailscale` with the CT notice; contract read in the v1.106.3 source): a
  real run on a test node against Let's Encrypt (ask the maintainer first: the name goes into
  the CT logs; the test tailnets must have HTTPS certificates on), the same in the helper, and a
  sign-in with another account changing the certificate.
- [ ] M3.2 GUI. Decided (2026-12-03): for a Tailscale network the certificate dialog offers
  "Issued by", Tailscale (Let's Encrypt) by default, the MyGo CA as the alternative. Let's
  Encrypt hides more names and addresses (only the node's own `<host>.<tailnet>.ts.net`), shows
  the lifetime as fixed and the CT notice; the MyGo CA keeps today's form; EasyTier networks
  have only the MyGo CA. The card shows the issuer, a failure's next retry, and "HTTPS
  certificates are off in this tailnet" with where to turn them on. Wording: the examples
  (`*.laptop.et.net`, "MagicDNS name") are EasyTier's and the command example is a Linux path
  on every system; make them fit the selected network and the platform.
- [ ] M3.3 Cross-engine coordination of default routes, exit nodes, subnet routes and underlay
  bypass (the exit-node choice itself moved to M2.7); overlap detection (EasyTier, tailnets, LAN),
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

v0.3.5–v0.3.7 are released. Phase 2: M2.0 (MyGo v0.11.1), M2.1 (engine model), M2.2 (LocalAPI
client), M2.3 (Tailscale cores), M2.4 (Tailscale worker) and M2.5 (sign-in and accounts,
signed in on WSL), M2.6 (tailnet DNS), M2.7 (one exit node across engines), M2.8 (GUI), M2.9
(per-engine core updates) and M2.10 (userspace acceptance with two tailnets on WSL and Windows)
done; TUN in the helper ran on WSL. Left in Phase 2: TUN on Windows (M2.4; the maintainer's own
helper and Tailscale's app run there), the smaller leftovers above, driving the GUI against a live
daemon (M2.8), the remaining sign-in paths (M2.5), `--purge` keeping identities (M2.4) and the
`etm` naming decision. Phase 3 started (maintainer, 2026-12-03): M3.1 built; next M3.2 (GUI),
then the real Let's Encrypt run (ask first: CT logs) and M3.3.
