# Tailscale upstream

What this application relies on from Tailscale, and what was verified against a real tailscaled.
Tailscale networks are being added in 0.4.0; see `PLAN.md` for what is not built yet.

## Licensing

Tailscale's code and binaries are BSD-3-Clause, compatible with GPL-3.0. `internal/tailscaleadapter`
copies a few structs from tailscale.com instead of importing it (about 550 modules); they carry
the notice and `LICENSE.tailscale` sits beside them, and `resources/NOTICE` repeats it for
binary distributions. The name is used only to say what is supported; no logo; EasyTier MyGo is
not affiliated with Tailscale Inc.

## Releases and verification

`https://pkgs.tailscale.com/{stable,unstable}/?mode=json` names the newest version of a track
(stable versions have an even minor number). Every package has `<file>.sha256` and `<file>.sig`.
The signature is ed25519 over blake2s-256 of the file followed by its length (little-endian
uint64), made by a signing key from `/distsign.pub`, which is itself signed (`/distsign.pub.sig`)
by one of the root keys pinned in `third_party/tailscale.json` (copied from tailscale.com
`clientupdate/distsign/roots`). Older versions stay downloadable under their file names.

| Platform | Package | Taken |
|---|---|---|
| Linux | `tailscale_<v>_<arch>.tgz` | `tailscaled`, `tailscale` |
| Windows | `tailscale-setup-<v>-<arch>.msi` (`x86` for 386) | `tailscaled.exe`, `tailscale.exe`, `wintun.dll` from `msiexec /a`, which needs no administrator rights and installs nothing |
| macOS | only the GUI app with its system extension | none: no standalone tailscaled is published |

`tools/deps check` reports the pinned and latest stable versions; a newer one is informational
and goes into `tested` after its live checks pass.

## LocalAPI contract

Each managed tailscaled has its own socket; the daemon talks to it through
`tailscaleadapter.Client`: HTTP/1.1 and JSON under `/localapi/v0/`, host name
`local-tailscaled.sock`, one connection per request (5 s), the IPN bus as a long-lived stream.

| Endpoint | Use | Client |
|---|---|---|
| `GET status` (`?peers=false`) | node, tailnet, peers, health, sign-in URL | `Status` |
| `GET` / `PATCH prefs` | read preferences; change those marked `…Set` | `Prefs`, `EditPrefs` |
| `POST start` | start the backend, optionally with an auth key | `Start` |
| `POST login-interactive` | ask for a sign-in URL (arrives as `BrowseToURL`) | `LoginInteractive` |
| `POST logout` | sign out (the identity becomes invalid) | `Logout` |
| `GET dns-config` | the tailnet's raw DNS settings | `DNSConfig` |
| `GET dns-query?name=&type=` | resolve through the instance; raw DNS answer | `DNSQuery` |
| `GET watch-ipn-bus?mask=N` | state, prefs, health and status changes | `WatchIPNBus` |

Failures are classified (`tailscaleadapter.KindOf`): `unavailable` (no socket), `unreachable`,
`timeout`, `denied` (403), `not-found` (404, an older tailscaled), `no-netmap` (503),
`rejected` (other 4xx, with tailscaled's reason), `server` (5xx), `parse`.

Secrets: an auth key goes only into the `start` request and never into an error; messages pass
through `Redact` (`tskey-…`, `privkey:…`, `nlpriv:…`). The sign-in URL is never logged. The
preferences' key material (`"Config"`) is not decoded.

## Verified behavior

tailscaled 1.104.7, linux-arm64 official tarball, userspace mode, never signed in (2026-12-02;
fixtures in `internal/tailscaleadapter/testdata`):

- A request with another host name is refused with 403; unknown endpoints answer 404.
- Without a network map, `dns-config` answers 503 with the text `no netmap`; `dns-query` still
  answers (an empty answer, no resolvers).
- `PATCH prefs` answers the whole preference set; an invalid route (host bits set) is refused with
  400 and `{"Error": …}`, while an invalid tag name is accepted locally (the control server judges
  it).
- The IPN bus mask is a decimal number; the first message carries the state as a number
  (`2` = NeedsLogin), the preferences, the status and the health warnings.
- The socket is created with mode 0666, so managed sockets live in 0700 directories; the state
  file is 0600 and its directory (`--statedir`) holds `tailscaled.state` and a DNS cache.
- Userspace mode configures no system DNS (`dns: OScfg: {}`).
