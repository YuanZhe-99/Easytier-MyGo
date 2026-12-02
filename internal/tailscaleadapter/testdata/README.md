# LocalAPI fixtures

Captured on 2026-12-02 from tailscaled 1.104.7 (linux-arm64, official tarball, SHA-256 checked),
run as a normal user with `--tun=userspace-networking --no-logs-no-support --encrypt-state=false`,
never signed in. The machine's hostname is replaced by `fixture-host`.

| File | Request |
|---|---|
| `status-needslogin.json` | `GET status` |
| `prefs.json` | `PATCH prefs` (CorpDNS off, AutoUpdate off, Hostname) |
| `prefs-rejected.json` | `PATCH prefs` with a route that has host bits (HTTP 400) |
| `dns-config-nonetmap.txt` | `GET dns-config` before sign-in (HTTP 503) |
| `dns-query.json` | `GET dns-query?name=example.com&type=A` before sign-in |
| `watch-initial.jsonl` | `GET watch-ipn-bus` with initial state, prefs, health and status |

Signed-in fixtures (peers, tailnet, DNS config) are captured in PLAN.md M2.5, after the maintainer
signs in.
