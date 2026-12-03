# LocalAPI fixtures

Captured on 2026-12-02 from tailscaled 1.106.3 (linux-arm64, official tarball, SHA-256 and
signature checked), run as a normal user with `--tun=userspace-networking --no-logs-no-support
--encrypt-state=false`, never signed in. The machine's hostname is replaced by `fixture-host`.

| File | Request |
|---|---|
| `status-needslogin.json` | `GET status` |
| `prefs.json` | `PATCH prefs` (CorpDNS off, AutoUpdate off, Hostname) |
| `prefs-rejected.json` | `PATCH prefs` with a route that has host bits (HTTP 400) |
| `dns-config-nonetmap.txt` | `GET dns-config` before sign-in (HTTP 503) |
| `dns-query.json` | `GET dns-query?name=example.com&type=A` before sign-in |
| `watch-initial.jsonl` | `GET watch-ipn-bus` with initial state, prefs, health and status |

Signed-in fixtures: captured on 2026-12-02 from tailscaled 1.104.7 run by the daemon (userspace,
shields up), signed in to the maintainer's tailnet (16 peers, 10 online), then passed through a sanitizer
that keeps only the backend state, OS names, DERP regions, the version and Tailscale's public
capability names. Everything else is a placeholder: names (`host-N`, `userN@example.com`,
`example.ts.net`), Tailscale addresses (`100.64.0.N`, `fd7a:115c:a1e0::N`), other addresses
(192.0.2.0/24, 198.51.100.0/24, 2001:db8::/32), keys, IDs and times. The sanitizer refuses its
output if any replaced original is still in it.

| File | Request |
|---|---|
| `status-signedin.json` | `GET status` (with peers) |
| `dns-config-signedin.json` | `GET dns-config` (MagicDNS on, no custom resolvers) |
