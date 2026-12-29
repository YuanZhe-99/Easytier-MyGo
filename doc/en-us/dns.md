# MyGo DNS

The daemon runs a unified local DNS resolver across all running EasyTier and Tailscale networks (`internal/dnsmanager`). It assigns predictable domain names to devices on every connected network, preserves compatibility with legacy EasyTier MagicDNS zones, integrates Tailscale MagicDNS and split DNS, forwards public queries over plain or encrypted upstream servers, and cleanly manages OS DNS routing rules without leaving stale system settings behind.

## Names

| Name | Answered when | Example |
|---|---|---|
| `<host>.<network>.mygo.internal` | Always, for every running EasyTier or Tailscale network | `nas.home.mygo.internal` |
| `<host>.<zone>` | The EasyTier network's document sets `[flags] accept_dns = true` (`<zone>` is `tld_dns_zone`, `et.net` by default) | `nas.et.net` |
| User alias under `mygo.internal` | Always; returns a `CNAME` to its target plus the target's `A`/`AAAA` records while running | `files.mygo.internal` → `nas.home.mygo.internal` |
| Reverse (`PTR`) of a virtual IPv4 | The address belongs to a running network | `2.126.126.10.in-addr.arpa` → `nas.home.mygo.internal` |
| Tailnet names (`<node>.<tailnet>.ts.net` and extra records) | The Tailscale network is signed in and running ([Tailscale networks](#tailscale-networks)) | `nas.tail1234.ts.net` |

- **Host labels (`<host>`)**: Normalized from the node's hostname in lowercase with runs of non-alphanumeric characters replaced by `-` (non-ASCII names use IDNA encoding via `dnsmanager.Label`). For Tailscale nodes, `<host>` is the first label of the node's unique MagicDNS name. Legacy `<zone>` names follow EasyTier's rule: the raw hostname is published only when it is already a single valid DNS label (`dnsmanager.LegacyLabel`).
- **Network labels (`<network>`)**: Defaults to a slug derived from the network's display name, disambiguated in creation order (`home`, `home-2`). Renaming a network updates its automatic label; setting an explicit label in **Settings › DNS** or via `easytier-mygo-ctl dns label` pins it across renames until cleared. `.internal` is reserved by ICANN for private networks, guaranteeing zero collision with public internet domains.
- **Records and TTL**: Answers return the node's virtual IPv4 (`A`) and IPv6 (`AAAA`) addresses with a 10-second TTL, including this device's own virtual node and excluding public EasyTier relay servers.
- **Conflict safety**: If two distinct nodes claim the same name, MyGo DNS refuses to guess — the name is withheld and reported as a conflict in **Settings › DNS** and `dns status`. (A single node reported across duplicate route entries with identical addresses counts as one node.)
- **Legacy zone bindings**: The first network to claim a legacy `<host>.<zone>` name binds it (`<state>/dns/bindings.json`). While that network is stopped, queries for that bound legacy name return `NXDOMAIN` locally rather than leaking upstream; if a second network claims the same legacy name, it is flagged as a conflict until the user binds a winner (`dns.bind`). Deleting a network removes its bindings.
- **Live evidence only**: Names exist only while their network is running. Stopping, failing, or deleting a network withdraws its names immediately.
- **Independent and Fusion modes**: Naming works identically in both network modes. In Fusion mode, reverse `PTR` lookups for overlapping virtual IPs follow `Settings.NetworkPriority`, and the Fusion SOCKS5/HTTP proxy resolves hostnames through `Manager.ResolveHost` to attach an owning-network hint so `<host>.<network>.mygo.internal` reaches shadowed peers even when another network has higher IP priority.

## What answers a query

While the resolver is active, queries are matched in strict precedence order:

1. **`mygo.internal` names**: Answered from the live registry, or `NXDOMAIN`. Never forwarded upstream.
2. **Local protection** covers active reverse zones and exact registered PTRs first, then `.local` and local-use reverse queries as described below.
3. **User forwarding rules** (longest suffix match first): Forwarded to that rule's configured DNS servers. User rules take precedence over tailnet split DNS.
4. **Tailnet suffixes** (longest suffix match first): Answered from the tailnet's own records, or forwarded to its split-DNS servers; queries under a tailnet's MagicDNS suffix that match no node return `NXDOMAIN` locally.
5. **Tailnet extra records** outside its suffixes: Answered from the live registry.
6. **Legacy EasyTier zones**: Answered from the registry when published by a running network, `NXDOMAIN` when bound to a stopped network, or forwarded to system DNS otherwise (so public domains such as `www.et.net` continue resolving normally).
7. **All other names**: Forwarded according to the ordered upstream list (`upstream_list`, defaulting to dynamic **System default DNS**), a selected `tailnet_upstream`, or — when no custom upstreams override it — the active Tailscale global exit node's DNS proxy.

Protection includes the `local` apex and descendants, reverse zones for IPv4 private, shared, link-local, loopback, and `0.0.0.0/8` space, and IPv6 unique-local, link-local, unspecified, and loopback addresses. Exact private records and bindings take precedence. User rules and tailnet split DNS may delegate a specific child of `local` or a reverse partition wholly inside a protected range; broad `arpa` rules, global exits, and default upstreams cannot claim the rest. Unmatched `.local` queries receive non-authoritative `REFUSED` (leaving multicast discovery to the OS), unknown local reverse names receive `NXDOMAIN`, and tailnet extra records cannot claim public `PTR` records.

This policy covers queries reaching MyGo DNS and `ResolveHost` while enabled. OS routing uses a narrower scope and leaves the entire `.local` zone to multicast discovery. During [Android standby](android.md#dns), if the local listener cannot resume, `netmux` returns `SERVFAIL` for `mygo.internal` and matched network zones while other names may go directly to physical network DNS. Forwarded queries never target MyGo DNS's own listener addresses (`127.0.0.153`, `169.254.53.53`), loopback port 53, Tailscale's `100.100.100.100`, or EasyTier's `100.100.100.101`.

## Upstream servers, Secure DNS and strategies

Public and unmatched domain queries ("Other names") use an ordered list of upstream servers (`Settings.UpstreamList`):

- **Dynamic System default DNS (`kind: "system"`)**: Placed first by default without hardcoding adapter IPs. OS adapter DNS server discovery (`DefaultUpstreams` / `System.Upstreams`) is cached briefly (2 seconds, serialized across concurrent queries) and invalidated immediately on network changes, route or settings updates, and upstream `SERVFAIL`, following Wi-Fi, Ethernet, and mobile network transitions automatically without repeated OS routing-table scans under query bursts. It can be reordered, removed (when at least one custom server is configured), or re-added at any time.
- **Custom & Secure DNS (`kind: "custom"`)**: Supports plain UDP (`1.1.1.1`, `8.8.8.8:53`, `[2606:4700:4700::1111]:53`, `udp://...`), TCP (`tcp://...`), **DNS-over-TLS** (`tls://1.1.1.1`, `tls://dns.google:853`, RFC 7858), and **DNS-over-HTTPS** (`https://cloudflare-dns.com/dns-query`, `https://dns.google/dns-query`, RFC 8484 over pooled HTTP/2). Hostname-based DoT and DoH servers never call the OS resolver (preventing recursion loops when Handle all DNS is active); they use an optional `bootstrap` IP or resolve their hostname directly against physical system DNS (or through their assigned exit node).
- **Per-server Direct vs. Exit-node routing (`route`)**:
  - **`direct` (default)**: Binds outbound sockets directly to the physical default-gateway interface (`BindDirectDial`: `IP_UNICAST_IF` / `IPV6_UNICAST_IF` on Windows, `IP_BOUND_IF` / `IPV6_BOUND_IF` on macOS, `SO_BINDTODEVICE` on Linux; Android sockets are excluded from `VpnService`), bypassing any active global exit node without modifying OS routing tables.
  - **`exit`**: Routes queries for that specific DNS server through a chosen exit node (`exit_network` + `exit_node`, or empty to follow the active global exit) independently of global host routing — supported across Tailscale and non-mini EasyTier networks in Desktop Fusion mode (auto-upgrading UDP DNS to RFC 1035 TCP over EasyTier's TCP SOCKS5 bridge), via `tsnet.Server.Dial` on Android Tailscale, and via userspace SOCKS5 on Desktop Independent Tailscale. Assigning two different exit nodes on the same network at once is rejected (`checkDNSExitConflicts`).
  - **Automatic direct fallback**: If an exit-routed DNS server's exit peer goes offline or stops answering, queries automatically fall back to direct routing (`QueryLog.DirectFallback`, `Status.UpstreamStates`) and surface a warning in **Settings › DNS**.
- **Query strategies (`Settings.UpstreamStrategy`)**:
  - `fallback` (**Ordered**, default): Queries servers in list order, starting the next server if the current one fails, returns `SERVFAIL`/`REFUSED`, or takes longer than 300 ms.
  - `strict` (**Strict order**): Waits for each server to fail or time out completely before trying the next (ideal when the primary server routes over a higher-latency exit node).
  - `parallel` (**Parallel**): Queries all configured entries concurrently and returns the fastest definitive response (`NOERROR` or `NXDOMAIN`).
  - `fastest` (**Fastest**): Tracks exponentially weighted moving-average latency per server with failure cooldowns and periodic re-probing, automatically preferring the lowest-latency healthy upstream.
- **Response caching, rebinding protection, and in-flight coalescing**: Positive answers cache for their DNS TTL (capped at 5 minutes), while empty answers and `NXDOMAIN` cache for the minimum of SOA TTL, minimum record TTL, and 60 seconds, isolated by strategy and route; cancellations, timeouts, instance handoffs, and direct-fallback replies bypass the response cache. Upstream answers mapping public domains to active virtual mesh subnets are dropped to prevent DNS rebinding attacks. Equivalent questions within the same policy generation, rule, network, suffix, ordered upstream selection, and route share a single in-flight upstream exchange (ignoring transaction ID and name case while preserving class, flags, and EDNS options; each caller enforces its own deadline, the last caller's departure cancels the exchange, and replies restore each caller's original question, ID, and aged TTLs).
- **Lifetime counters (`Manager.Metrics()`)**: Internal metrics expose aggregate lifetime counts without domain names or endpoints: `UpstreamRequests` counts submitted upstream exchanges (including retries, bootstrap lookups, and instance handoffs), `ProbeRequests` counts health probes (which bypass caching and in-flight sharing), `SystemProbes` counts OS DNS Client probes, `CacheHits` counts cache reuse, and `Coalesced` counts callers joining an ongoing exchange. Because these counters measure distinct stages, they are not summed to estimate user query volume.

## Tailscale networks

A signed-in, running Tailscale network (`Running` state with a non-expired key) contributes its tailnet DNS configuration (`dns-config`, refreshed on start, on IPN bus events, and every 30 s):

- **MyGo and MagicDNS names**: Every peer receives both `<host>.<network>.mygo.internal` and its `<node>.<tailnet>.ts.net` MagicDNS name (plus tailnet extra records).
- **Split DNS**: Domain suffixes configured in the tailnet admin console are routed to MyGo DNS and forwarded either through `tailscaled`'s LocalAPI `dns-query` (in userspace / Fusion mode) or directly to the split-DNS servers over plain DNS / DoH (in Independent TUN mode). Responses from tailnet split-DNS servers bypass rebinding filtering because private corporate resolvers intentionally return private subnet addresses.
- **Global tailnet DNS (`tailnet_upstream`)**: Optional setting in **Settings › DNS** (or `dns tailnet-upstream`) allowing one running Tailscale network's global DNS servers to answer unmatched public names.
- **Exit-node DNS**: When a Tailscale peer acts as the global exit node and no custom upstream list overrides it, unmatched queries route through that exit peer's DNS proxy (`ExitDNS`) and return `SERVFAIL` on error rather than leaking directly.
- **Namespace isolation**: Tailnets cannot claim `mygo.internal` or `arpa` zones. Overlapping split-DNS suffixes claimed by two tailnets at once are reported as conflicts in `dns status`.

## System DNS

Only the privileged helper (on desktop) or the Android `VpnService` modifies OS DNS routing. In **No privileges** mode, OS DNS settings remain untouched (`StateUnavailable`), while read-only system DNS discovery (`DefaultUpstreams`), `dns query`, **Look up**, and the No-privileges Fusion proxy (`Manager.ResolveHost` when Handle all DNS is enabled) all remain available.

| Platform | OS Mechanism | Local Listener | Teardown & Ownership |
|---|---|---|---|
| **Windows** | NRPT registry rules under `HKLM\...\Dnscache\Parameters\DnsPolicyConfig` with `{00000000-5b7f-4e2a-9c1d-e7a5…}` key prefixes, with normal `RefreshPolicyEx` on change | `127.0.0.153:53` | Removes only keys matching MyGo's prefix; distinguishes absent NRPT branches from registry errors so failed cleanups stay queued for retry |
| **macOS** | Zone files in `/etc/resolver/<zone>` (written via `os.OpenRoot` with `ValidZone` checks and an explicit MyGo header) plus a `scutil` dynamic store supplemental entry for catch-all DNS | `127.0.0.1:53` | Deletes only header-marked files (leaving third-party resolver files intact even on zone collision), rejects symlinked `/etc/resolver`, and withdraws the dynamic store entry |
| **Linux** | `systemd-resolved` per-link routing domains (`~zone`, or `~.` for catch-all) attached to a dedicated dummy interface `etmdns` | `169.254.53.53:53` on `etmdns` | Verifies dummy interface type and owner alias before modifying or deleting `etmdns`, leaving unrelated interfaces untouched |
| **Android** | `VpnService` DNS (prefers `100.100.100.53`, relocates on conflict) and search domains relayed by `netmux` | App-internal loopback port | Released automatically when the VPN interface closes |

- **Idempotent reconciliation and generation invalidation**: System adapters normalize zone sets and repair drift only in owned entries while preserving unrelated OS rules (avoiding global DNS cache flushes during routine updates). Windows compares namespaces, servers, and options in owned NRPT keys, writes new keys before deleting obsolete ones, and restores its previous rule set before retrying `RefreshPolicyEx` if a policy reload fails; macOS skips unchanged owned files and updates its dedicated dynamic-store entry on initial sync and server changes; Linux tracks applied steps by link index to skip redundant commands. Whenever host links, DNS settings, the name registry, or routing tables advance the resolution generation, active Fusion UDP proxy associations flush cached answers and misses and discard late replies from older generations, while host link transitions also schedule an OS DNS drift check.
- **Loop-safe "Handle all DNS"**: Catch-all routing (`.` / `~.`) is enabled only after pre-route and post-route health probes pass (`checkAllPre`, `checkAllPost`): on Windows the OS DNS Client must reach the local resolver (`Prober`), configured upstream servers must answer a root NS probe within 4 seconds, and an immediate post-route nonce query (`_loop-<random>.invalid`) must confirm that catch-all routing did not create a forwarding loop with another VPN or TUN proxy. If any check fails, catch-all routing is immediately withdrawn while private network zones (`mygo.internal`, `et.net`, `ts.net`) keep working, and **Settings › DNS** displays the pause reason (`unreachable`, `no-answer`, or `loop`).
- **Windows DNS Client probe lifecycle**: Windows uses cancellable `DnsQueryEx` when available (falling back to synchronous `DnsQuery` on older builds) with a 1.5-second manager wait cap; the single native probe slot stays reserved until the OS callback completes even after cancellation, reusing a successful probe for one retry interval and failures for up to 10 seconds.
- **Crash and uninstall cleanup**: Owned OS rules are reconciled on startup after a crash and removed on last-network stop or helper uninstallation (retrying on transient cleanup errors, and invoking `easytier-mygo-svc dns-cleanup` via `ExecStopPost` on Linux).
- **Direct-DNS applications**: Applications that bypass the OS resolver (such as browsers with built-in DoH enabled, `nslookup` on Windows, or `dig` on macOS) query their target servers directly and do not use OS split-DNS rules unless pointed at the local MyGo DNS listener.

## EasyTier's own MagicDNS

Whenever MyGo DNS actively manages OS DNS on a supported platform, EasyTier networks configured with `[flags] accept_dns = true` launch with a temporary runtime copy (`<state>/run/<id>/core.toml`) where `accept_dns` is projected to `false`. Your saved TOML document keeps `accept_dns = true` (telling MyGo DNS to publish that network's `<host>.<zone>` names), while preventing EasyTier's built-in DNS server from competing for system DNS settings. Turning MyGo DNS off restores EasyTier's native MagicDNS behavior.

## Certificates

When MyGo DNS is enabled, certificate jobs bound to a network ([certificates.md](certificates.md)) automatically include `<host>.<network>.mygo.internal` in the certificate's Subject Alternative Names alongside `<host>`, `<host>.<zone>`, and the virtual IPv4 address.

## Settings

Stored in `<state>/dns/settings.json`:

| Field | Default | Meaning |
|---|---|---|
| `off` | `false` | Disables MyGo DNS routing and leaves EasyTier's built-in MagicDNS to each network document |
| `all` | `false` | **Handle all DNS**: routes all system DNS queries (or Fusion proxy queries in No privileges mode) through MyGo DNS while pre/post loop checks pass |
| `upstream_list` | `[system]` | Ordered list of upstream servers (`{kind: "system"|"custom", address, bootstrap, route: "direct"|"exit", exit_network, exit_node, exit_name}`) |
| `upstream_strategy` | `"fallback"` | Query strategy across `upstream_list`: `fallback` (Ordered), `strict`, `parallel`, or `fastest` |
| `upstreams` | — | Legacy flat upstream array, automatically migrated into `upstream_list` when `upstream_list` is unset |
| `rules` | — | Suffix forwarding rules (`{suffix, servers}`); `mygo.internal` cannot be forwarded externally |
| `aliases` | — | Custom `{alias: target}` records under `mygo.internal` (live node names take precedence over aliases) |
| `tailnet_upstream` | `""` | Optional Tailscale network ID whose global DNS servers answer unmatched queries while connected |

## Local API and CLI

All `dns.*` local API operations require write-tier authorization because `dns.status` includes the recent query log.

| Request | Arguments (`Request.DNS`) | Response |
|---|---|---|
| `dns.status` | — | `Response.DNS` (`dnsmanager.Status`: active state, routed zones, pause status, detected system DNS, upstream states, exit candidates, network zones, conflicts, last 100 queries) |
| `dns.set` | `settings` | Updated `dnsmanager.Status` |
| `dns.query` | `name`, `type` (default `A`) | `Response.DNSQuery` (records, matched rule, answering server, exit route or direct fallback) |
| `dns.bind` | `name`, `Request.Network` | Updated status binding a legacy `<host>.<zone>` name to the chosen network |
| `dns.label` | `label`, `Request.Network` | Updated status setting `<label>.mygo.internal` (empty `label` restores automatic naming) |

```bash
easytier-mygo-ctl dns status
easytier-mygo-ctl dns query nas.home.mygo.internal
easytier-mygo-ctl dns strategy parallel
easytier-mygo-ctl dns upstream-add https://1.1.1.1/dns-query --direct
easytier-mygo-ctl dns upstream-add tls://dns.google --bootstrap 8.8.8.8 --exit NETWORK-ID:10.126.126.5
easytier-mygo-ctl dns upstream-move 2 1
easytier-mygo-ctl dns upstream-remove 3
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

- Reverse DNS routing covers IPv4 subnets at octet boundaries (up to 256 zones per network); IPv6 reverse zones (`ip6.arpa`) are not routed into the OS.
- On Linux, automatic OS DNS routing requires `systemd-resolved` managing `/etc/resolv.conf` or `nsswitch.conf`; setups using standalone `resolv.conf` or unmanaged resolvers report OS routing as unsupported without modifying files. On Windows, active Group Policy NRPT rules take precedence over local NRPT rules and prevent local routing.
- When **Handle all DNS** forwards queries directly to detected physical adapter resolvers, per-interface split search domains managed by third-party VPN clients on Windows or macOS are bypassed unless added as forwarding rules.
