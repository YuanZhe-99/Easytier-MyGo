# Configuration

## Raw documents

Every network profile is stored as a raw TOML document: EasyTier's native configuration format for EasyTier networks, or EasyTier MyGo's concise TOML schema for Tailscale networks ([Tailscale documents](#tailscale-documents)). The raw text file is always the single source of truth — form edits never parse and re-serialize the entire file, so user comments, key ordering, formatting, and unrecognized upstream fields remain intact.

- **Revisions and conflict checks**: Each revision is identified by the SHA-256 hash of its text. Every save specifies the base revision it edited; if the file changed on disk or in another session, the save fails with `conflict` rather than overwriting concurrent edits.
- **Atomic writes and backups**: Configuration writes use atomic file replacement and retain the ten most recent backup copies per network.
- **Drafts vs. activation**: Incomplete or invalid drafts can be saved safely while editing. Connecting or applying a configuration runs pre-flight validation first — including UUID validation for `instance_id`, IP validation (rejecting CIDR suffixes) for `exit_nodes`, helper path-safety checks, and `easytier-core --check-config` (or `libeasytier_ffi` `parse_config` on Android).

## Form projection

The graphical form edits a typed projection of the TOML document (`configdoc.Values`). When saving from the form, `configdoc.Changes` identifies only the modified fields and `configdoc.ApplyValues` rewrites their exact byte spans in the raw document, re-parsing the result to guarantee valid TOML. Advanced structures not represented in the form (such as custom ACL tables) remain editable in the **TOML** tab and untouched when saving form fields.

New EasyTier networks receive a generated UUID `instance_id` automatically; if an imported file leaves `instance_id` blank or missing, the form populates a fresh UUID on the next save and provides a **Generate new** button.

## Core versions and EasyTier mini

The configuration projection supports both EasyTier 2.6 and 2.7 schemas, including both WireGuard VPN portal formats (client CIDR range in 2.6 vs. named `[[vpn_portal_config.clients]]` entries in 2.7), `tcp_stun_servers`, `socket_mark`, `prefer_peer_relay`, `derp://` peer URIs, and optional `[[port_forward]]` `comment` descriptions. `configdoc.VersionConflicts` warns in the editor whenever a document uses settings that the currently selected core version ignores or rejects.

**EasyTier mini copies**: Because EasyTier mini silently ignores unsupported configuration sections rather than reporting errors, EasyTier MyGo never switches an existing network to mini in place. Instead, **Make a mini copy** (`network.mini-copy`) creates a separate profile named `<name> (mini)` from the saved document with unsupported fields stripped (`configdoc.StripForMini`) and a fresh `instance_id`, preserving the original profile untouched. In a mini copy's editor, unsupported fields are clearly highlighted.

## Tailscale documents

A Tailscale network profile (`network.create` with engine `tailscale`, or `easytier-mygo-ctl tailscale create`) starts from `tsdoc.Template()`. `tsdoc.Parse` rejects unknown keys so typos or pasted EasyTier settings never fail silently:

| Key | Default | Meaning |
|---|---|---|
| `mode` | `"userspace"` | `"userspace"` runs without admin rights and exposes the tailnet via local proxies (or Fusion mode). `"tun"` creates a whole-computer virtual adapter in the privileged helper (one Tailscale TUN network in Independent mode; [run-modes.md](run-modes.md)). |
| `hostname` | `""` | Device name advertised to the tailnet (`""` uses the OS hostname; max 63 bytes). `easytier-mygo-ctl tailscale hostname` updates only this span and applies it; MagicDNS follows unless overridden in the Tailscale admin console. |
| `port` | `0` | UDP listen port for direct WireGuard traffic (`0` picks an available port automatically). |
| `socks5`, `http_proxy` | `""` | Optional local loopback listen addresses for SOCKS5 and HTTP outbound proxies in userspace mode (must be distinct loopback ports). |
| `accept_routes` | `false` | Accept subnet routes advertised by other nodes on the tailnet. |
| `advertise_routes` | `[]` | CIDR ranges shared by this device with the tailnet (network prefixes only; no `/0` default routes). |
| `advertise_exit_node` | `false` | Offer this device as an exit node on the tailnet (advertises `0.0.0.0/0` and `::/0`). |
| `shields_up` | `false` | Block all incoming connections from other tailnet devices. |
| `control_url` | `""` | Custom coordination server URL (such as Headscale). Must use `https://` (plain `http://` is allowed only on loopback) without credentials or query strings. Changes apply on the next sign-in while signed out; changing it on a signed-in node flags `control_changed` until re-authenticated. |

The daemon reconciles these settings as `tailscaled` preferences (`tsdoc.Prefs`) after startup, once per minute, and whenever external state changes, alongside managed invariants: `CorpDNS` enabled only in userspace mode, built-in Tailscale auto-updates disabled, and unattended mode (`ForceDaemon`) enabled. If `tailscaled` rejects a preference update, the revision is marked failed and rolled back. Account authentication (`tailscale.login` / `tailscale.logout`) and global exit-node selection live outside the TOML document.

## Save and apply

Saving writes the TOML file on disk without disturbing a running network. Applying is an explicit second step that snapshots a frozen copy of the saved revision and restarts the network's engine. If the new revision fails health checks during its 30-second confirmation window, the supervisor automatically rolls back to the previously running revision and records the failure reason.

**Runtime startup projections**: Certain host-wide features adjust only the temporary runtime copy (`<state>/run/<id>/core.toml`, mode `0600`) passed to `easytier-core`, leaving the saved document and its revision hash untouched:
- When MyGo DNS manages system DNS ([dns.md](dns.md)), `[flags] accept_dns = true` is projected as `false` at launch so EasyTier's built-in DNS server does not conflict with MyGo DNS.
- Cross-network exit-node selection projects `exit_nodes` only onto the active exit network's runtime copy.
- In Fusion mode, EasyTier engines run with projected `no_tun = true`, `use_smoltcp = true`, and a loopback `socks5_proxy` bridge.
- New EasyTier templates default to `[flags] disable_relay_data = true` (also projected by default on Android unless explicitly set to `false` in the document).

## Exit node

A computer or phone uses at most one global exit node at a time across all running EasyTier and Tailscale networks. The selection is stored in `<state>/exit.json` (`localapi.ExitChoice`: network ID, node identifier, display name, and `allow_lan`) rather than inside individual TOML documents, and is managed via **Settings › Exit node**, `exit.list` / `exit.set`, or `easytier-mygo-ctl exit list | use NETWORK NODE|list [--allow-lan] | off`.

- **Candidates**:
  - **Tailscale**: Peers advertising `ExitOption` (selected by `NodeID`). In Independent mode only a TUN network's peers can act as a global exit (userspace peers appear as `proxy-only`, and macOS requires Fusion mode); in Fusion mode any running Tailscale network can provide the global exit.
  - **EasyTier**: Online peers on a TUN-capable or Fusion network (verified on demand via `network.exit-test`, since EasyTier's wire protocol does not advertise exit capability), plus the document's configured `exit_nodes` list as a combined failover entry (`list`). EasyTier mini and unprivileged Independent `no_tun` networks cannot route system-wide exit traffic.
- **Applying the choice**: Tailscale networks apply `ExitNodeID` (and **Allow LAN access**) immediately via LocalAPI preferences. EasyTier networks project the chosen peer IP (or `exit_nodes` list) into the active network's runtime config and clear `exit_nodes` from all other running EasyTier networks, restarting only affected instances without modifying saved TOML files.
- **Route lease and underlay bypasses**: Only the chosen network holds the daemon's exit-route lease (`daemonExitLease`). When `internal/exitroute` installs split default routes (`0.0.0.0/1` and `128.0.0.0/1`, journaled before kernel changes for crash-safe cleanup), it also maintains `/32` physical-gateway bypass routes (`Daemon.underlayFor`) covering configured peer endpoints, active socket remotes, and Tailscale direct/DERP endpoints across all running networks so virtual mesh tunnels never loop into the exit tunnel.
- **Desktop reconciliation and bypass hostname cache (`exitroute.Manager`)**: Startup recovers any crash journal first; when no exit needs status inspection and no owned routes or journal entries remain, routine reconciliation skips OS route-table enumeration (configured exits may still inspect routes for status even when automatic routing is disabled). Bypass hostnames share a 2-second DNS resolution budget outside the manager lock where only the newest sync generation can commit: resolved IPs cache for 5 minutes, failed lookups wait 30 seconds before retry, replaced addresses retain up to 1 extra minute of grace, and exit withdrawal proceeds immediately without waiting for in-flight hostname lookups.
- **DNS behavior**: When a Tailscale exit node routes global traffic and no custom upstream list overrides it, public DNS queries automatically forward through that exit node's DNS proxy ([dns.md](dns.md)). Custom DNS servers in **Settings › DNS** can independently choose **Direct** (bound to the physical gateway adapter) or a dedicated **Exit node** without changing global OS exit routes.

## Route overlaps

Networks running with their own virtual adapter in Independent mode install OS routes for their virtual subnet and any accepted shared subnets (`proxy_cidrs` on EasyTier; `100.64.0.0/10`, `fd7a:115c:a1e0::/48`, and `accept_routes` ranges on Tailscale). Whenever one of those ranges overlaps an active local physical interface or another running network's routed range, the daemon reports the overlap in `NetworkStatus.Overlaps` (`internal/routemap`), displays a warning callout on the network pane, and prints an `overlap:` line in `easytier-mygo-ctl list`. Routes are never silently altered or blocked, because overlapping a home LAN subnet while physically away or at home may be intentional; switching to **Fusion mode** resolves multi-network subnet collisions cleanly via host routing and network priority.

## Secrets

- **EasyTier secrets**: `network_secret` and private keys are masked in the UI, stripped from `easytier-cli node` responses before caching, excluded from API snapshots, logs, events, and diagnostic bundles, and stored only in `0600` profile and runtime files inside the state directory.
- **Tailscale identities and auth keys**: Tailscale TOML documents contain no secrets. Device state (`tailscaled.state`) lives in `<state>/identities/<id>/` (`0700` directory, `0600` file) with up to five automatic rolling backups captured after sign-in, key rotation, and before engine upgrades. If `tailscaled.state` is missing, empty, or corrupted at startup, the supervisor restores the newest valid backup rather than letting `tailscaled` silently register a duplicate node; if no valid backup exists for a corrupted file, startup stops safely without overwriting it. Signing out deletes identity backups because the control server has invalidated the node key; deleting the network removes the identity directory. One-time auth keys are passed only in the `start` API call and never written to disk, logs, or error messages.
