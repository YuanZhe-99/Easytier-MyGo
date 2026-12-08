# MyGo DNS

The daemon runs one DNS resolver for every network (`internal/dnsmanager`). It gives each
computer of a running network a name, answers the older EasyTier MagicDNS names of networks that
used them, forwards every other name, and routes this computer's queries for those names to
itself. EasyTier's own MagicDNS no longer changes the system's DNS while MyGo DNS does this.

## Names

| Name | Answered when | Example |
|---|---|---|
| `<host>.<network>.mygo.internal` | always, for every running network | `nas.home.mygo.internal` |
| `<host>.<zone>` | the network's document has `[flags] accept_dns = true`; `<zone>` is its `tld_dns_zone`, `et.net` by default | `nas.et.net` |
| an alias of the user's under `mygo.internal` | always; a `CNAME` to its target, followed by the target's addresses when it is a running network's name | `files.mygo.internal` → `nas.home.mygo.internal` |
| reverse (`PTR`) of a virtual address | the address belongs to a running network | `2.126.126.10.in-addr.arpa` → `nas.home.mygo.internal` |
| a tailnet's own names: `<node>.<tailnet>.ts.net` and its extra records | its Tailscale network is signed in and running ([Tailscale networks](#tailscale-networks)) | `nas.tail1234.ts.net` |

- `<host>` is the node's hostname in lower case, every run of characters other than letters and
  digits replaced by `-`; a name in another script is IDNA-encoded (`dnsmanager.Label`). A
  Tailscale node's `<host>` is the first label of its MagicDNS name, which is unique in its
  tailnet. Legacy
  `<zone>` names keep EasyTier's rule: the hostname as it is, only when it is one DNS label
  (`dnsmanager.LegacyLabel`).
- `<network>` is the network's label. By default it follows the network's name, unique among the
  networks in creation order (`home`, `home-2`), so renaming the network moves its names. A label
  set in Settings › DNS or with `dns label` (`profiles.Profile.DNSLabel`) stays through renames;
  clearing it follows the name again. A label 0.3.5 stored that is what the name gives is
  dropped at start, so the network follows its name (`migrateDNSLabels`). `.internal` is reserved by ICANN for private use, so these names never
  collide with public ones.
- Answers carry the node's virtual IPv4 (`A`) and IPv6 (`AAAA`), with a TTL of 10 s. This
  computer's own node is included. Public relay servers are not.
- **Same names are not merged.** A name two different nodes claim is not answered and is listed
  as a conflict (Settings › DNS, `dns status`). One node reported twice with the same addresses
  is one name.
- **Legacy names are bound to a network.** The first network to claim a legacy name alone keeps
  it (`<state>/dns/bindings.json`). While that network is stopped the name answers "no such
  name" and is never forwarded; another network claiming it is a conflict until the user picks a
  network (`dns.bind`). Deleting a network drops its bindings.
- Names come only from running networks. A network that stops, fails or is deleted takes its
  names away at once; nothing is answered from old data.
- **Shared across Independent and Fusion modes.** MyGo DNS serves both network modes identically:
  `<host>.<network>.mygo.internal` namespaces each network by its label and Tailscale's unique
  `*.tailXXXX.ts.net` suffixes never collide across tailnets. In Fusion mode, reverse `PTR` lookups
  for colliding virtual IP addresses follow `Settings.NetworkPriority` (`Registry.SetPriority`), and
  the Fusion SOCKS5/HTTP proxy resolves domain names via `Manager.ResolveHost` to obtain the owning
  network ID hint so dials to `<host>.<network>.mygo.internal` reach shadowed peers even when
  another network holds higher IP priority (while unknown private names return NXDOMAIN without
  leaking upstream).
- **Idle power:** `Manager.Run` disarms its 60 s system-DNS retry timer whenever system DNS is off,
  unavailable, idle, or healthy (`StateOff`, `StateUnavailable`, `StateIdle`, `StateActive`), arming
  it only when system DNS setup failed or is unsupported.

## What answers a query

In this order:

1. A name under `mygo.internal`: the registry, or "no such name". Never forwarded.
2. A name in a running network's reverse zone: the registry, or "no such name". Never forwarded.
3. A name under a forwarding rule's suffix (longest suffix first): the rule's servers. The
   user's rules win over every tailnet.
4. A name under a tailnet's suffix (longest first): the tailnet's own name, else its split DNS
   servers; a suffix without servers (the MagicDNS suffix) answers "no such name" for the rest.
5. A tailnet's extra record outside its suffixes: the registry.
6. A name in a legacy zone: the registry when a running network publishes it, "no such name"
   when it is bound to a network that does not answer now, otherwise this computer's servers. A
   public name such as `www.et.net` keeps resolving.
7. Any other name: this computer's servers, or the tailnet chosen for all other names. Names
   reach the resolver this way only with "Handle all DNS" on, or for a moment while the routing
   changes.

Forwarded queries go to the configured servers, else to this computer's own (below), never to
the resolver itself, `127.0.0.0/8`, Tailscale's `100.100.100.100` or EasyTier's
`100.100.100.101`. The servers are asked in order; the next one starts when the previous has not
answered within 300 ms, so a dead server does not fail the query. Answers are cached for their
TTL (at most 5 minutes; "no such name" at most 1 minute). An answer from this computer's servers
that points a public name at an address of a running network is dropped (DNS rebinding).

## Tailscale networks

A Tailscale network contributes while it is signed in and running (`NetworkStatus.Tailscale`
state `Running`, key not expired). Signing out through this application or stopping takes
everything away at once; a key that expires, or a sign-out from elsewhere, at the network's next
check (at most 10 s). Its tailscaled's DNS config (`dns-config`) is read when the node starts running and
every 30 s (PLAN.md D5):

- **Its nodes** get `<host>.<network>.mygo.internal` names like any network's.
- **Its own names** (each node's MagicDNS name and the tailnet's extra records, `A`/`AAAA` only)
  are answered by the resolver; the MagicDNS suffix is routed to it.
- **Split DNS** suffixes are routed to the resolver and forwarded: a userspace network through
  its own tailscaled (`dns-query`, which knows the tailnet's servers and reaches them through the
  tailnet); the TUN network straight to the servers, plain DNS first, then DNS-over-HTTPS.
  Tailscale's `100.100.100.100`, loopback and exit-node DNS proxies (`http://`) are never used, so
  this computer never depends on tailscaled for DNS. Answers through a tailnet are not
  rebinding-filtered: its private servers answer with private addresses by design.
- **Global servers** ("Override local DNS") are off by default. Settings › DNS or `dns
  tailnet-upstream` picks one Tailscale network whose global servers answer all other names
  while it runs (through its tailscaled in userspace mode); when it stops, this computer's servers
  answer again.
- **Exit node.** While the computer's exit node is a tailnet node that carries this computer's
  traffic ([configuration.md](configuration.md)), all other names go through that node's DNS
  proxy (`NetworkDetail.Tailnet.ExitDNS`: DNS over HTTP to the node's tailnet address, rule
  `exit`) instead of this computer's servers, so lookups leave where the traffic does; a failure
  answers `SERVFAIL` rather than falling back. A `tailnet_upstream` choice still comes first.
- **Never**: a tailnet cannot answer or route anything under `mygo.internal` or `arpa` (PLAN.md
  D9). A suffix or name two tailnets claim is a conflict, listed in `dns status`, and neither
  gets it. Search domains are shown (`NetworkDetail.Tailnet.Domains`), never applied. Reverse
  zones of tailnet addresses are not routed, so Tailscale's own app keeps answering them.
- Tailscale's own app on this computer signed in to the same tailnet routes the same suffix to
  its resolver; both answer the same names.

The network's DNS as Tailscale sent it is in `NetworkDetail.Tailnet` (suffix, split routes,
global servers, search domains, extra records); `dns status` lists each tailnet's routes.

## System DNS

Only the privileged helper routes this computer's DNS. In No privileges mode the names exist
(Look up and `dns query` answer them), but nothing on the system changes. The resolver serves
and routes only while MyGo DNS is on and at least one network runs; otherwise everything it set
is removed.

| System | Mechanism | Resolver | Removed by |
|---|---|---|---|
| Linux | systemd-resolved per-link settings on a dummy interface `etmdns`: DNS server, `~zone` routing domains (`~.` and default route for all DNS), LLMNR, mDNS, DNSSEC and DNS over TLS off | `169.254.53.53:53` on `etmdns` | deleting `etmdns`, which drops its settings |
| Windows | NRPT rules under `HKLM\SYSTEM\CurrentControlSet\Services\Dnscache\Parameters\DnsPolicyConfig`, keys `{00000000-5b7f-4e2a-9c1d-e7a5…}` (one rule per forward zone and `.` for all DNS so a colliding third-party rule cannot drop unrelated zones, plus reverse zones in chunks of at most 50; leading zeros sort ahead of random GUIDs such as leftover EasyTier MagicDNS rules; legacy `{6d3c8e1a-5b7f-4e2a-9c1d-e7a5…}` keys are cleaned up too), then a machine policy refresh (`RefreshPolicyEx`, which makes the DNS Client reread NRPT), `ipconfig /registerdns` and `/flushdns` | `127.0.0.153:53` | deleting the keys with that prefix |
| macOS | `/etc/resolver/<zone>` files marked with the app's header; for all DNS a supplemental entry in the dynamic store (`scutil`) | `127.0.0.1:53` | deleting the marked files and the entry |
| Android | the app's VPN: its DNS server is `100.100.100.53`, which `netmux` relays to the resolver; the networks' search domains ([android.md](android.md)) | a loopback port inside the app | the VPN closing |

- Linux is supported only when `/etc/resolv.conf` points at resolved's stub (or `nsswitch.conf`
  asks `resolve` first) and resolved answers; otherwise nothing is changed and the reason is
  shown. Windows refuses when group policy holds NRPT rules of its own (Windows then ignores the
  local table).
- This computer's own servers: resolved's upstreams (`/run/systemd/resolve/resolv.conf`), the DNS
  servers of the network adapters that are up (Windows), `/etc/resolv.conf` (macOS), the phone's connection (Android).
- **Nothing is left behind.** The daemon removes its routing when it stops. At start it first
  removes whatever an earlier daemon left. On Linux the helper unit also runs
  `easytier-mygo-svc dns-cleanup` after every stop (`ExecStopPost`), so a crash cannot leave
  names routed to a resolver that is gone; `helper uninstall` runs it too. Settings MyGo DNS did
  not write (other links, other NRPT rules, other resolver files) are never touched.
- Programs that do their own DNS (browsers with secure DNS, `nslookup` on Windows, `dig` on
  macOS) do not see these names.

## EasyTier's own MagicDNS

While MyGo DNS takes over (it is on and the system adapter is supported), a network whose
document turns `accept_dns` on starts with it off: the core starts with a copy of the frozen
revision, `<state>/run/<id>/core.toml` (0600), in which only `accept_dns` changed
(`supervisor.Config.Project`). The user's document and its revision stay as they are, and
`accept_dns = true` keeps the network's legacy names, now answered by MyGo DNS. Turning MyGo DNS
off, or a computer it cannot route, starts the cores with their documents unchanged. Turning
MyGo DNS on or off restarts the running networks that use MagicDNS once. EasyTier mini has no
MagicDNS.

## Certificates

A certificate job for a network carries `<host>.<network>.mygo.internal` while MyGo DNS is on,
next to the names it already had (`<host>`, `<host>.<zone>`, the virtual IPv4); no name is
dropped, so an existing `https://nas.et.net` keeps its certificate
([certificates.md](certificates.md)). A name is changed only in its own certificate; DNS never
redirects one name to another.

## Settings

Stored in `<state>/dns/settings.json`:

| Field | Default | Meaning |
|---|---|---|
| `off` | false | MyGo DNS off: nothing routed, EasyTier's MagicDNS as each document says |
| `all` | false | Handle all DNS: every query of this computer comes to the resolver |
| `upstreams` | — | Servers for forwarded names (`ip` or `ip:port`); empty: this computer's own |
| `rules` | — | `{suffix, servers}`: names under a suffix go to their own servers; `mygo.internal` cannot be forwarded |
| `aliases` | — | `{alias: target}`: names under `mygo.internal` of the user's own; a network's own name wins over an alias |
| `tailnet_upstream` | — | A Tailscale network whose global servers answer all other names while it runs; empty: this computer's own |

## Local API and CLI

All `dns.*` requests are write tier: the status holds the recent queries.

| Request | Arguments (`Request.DNS`) | Answer |
|---|---|---|
| `dns.status` | — | `Response.DNS` (`dnsmanager.Status`: state, routed zones, servers, networks, names, conflicts, the last 100 queries) |
| `dns.set` | `settings` | status, after applying them |
| `dns.query` | `name`, `type` (`A` by default) | `Response.DNSQuery`: answers, the rule and server that answered |
| `dns.bind` | `name`, `Request.Network` | status; the legacy name stays with that network |
| `dns.label` | `label`, `Request.Network` | status; the network's names move to `<label>.mygo.internal`; an empty `label` follows the network's name (`NetworkInfo.LabelAuto`) |

`NetworkStatus.DNSZone` and `PeerInfo.DNSName` carry a network's zone and each node's name while
MyGo DNS answers them; the peer rows copy that name ([gui.md](gui.md)).

```bash
easytier-mygo-ctl dns status
easytier-mygo-ctl dns query nas.home.mygo.internal
easytier-mygo-ctl dns rule-add corp.example 10.8.0.53
easytier-mygo-ctl dns alias files.mygo.internal nas.home.mygo.internal
easytier-mygo-ctl dns all on
easytier-mygo-ctl dns label NETWORK-ID lab
easytier-mygo-ctl dns label NETWORK-ID
easytier-mygo-ctl dns bind nas.et.net NETWORK-ID
easytier-mygo-ctl dns tailnet-upstream NETWORK-ID
easytier-mygo-ctl dns off
```

## Limits

- IPv6 reverse zones are not routed; a network's reverse zones cover its IPv4 range at octet
  boundaries (at most 256 zones).
- Linux needs systemd-resolved; NetworkManager without it, plain `resolv.conf` and other local
  resolvers are reported as not supported.
- "Handle all DNS" forwards to this computer's servers directly, so another link's own routing
  (a VPN's search domain on Windows or macOS) is not followed for names that reach the resolver.
- A tailnet's resolvers meant only for use with an exit node are left out; the exit node's own
  DNS proxy is used while it carries this computer's traffic.
