# PLAN: remaining live-hardware verifications and open items

Active multi-step and hardware-gated verification items that remain open after completed phases moved into `doc/en-us/`. Remove items here as soon as they are verified or decided.

## Live hardware and external-environment checks

- [ ] **Fusion adapter changes**: Exercise Wintun and macOS utun backend changes on isolated hosts, including conflicting local routes and active exit nodes. Verify VPN renumbering on a physical Android phone. Publish the matching MyGo-Network adapter filtering change before updating the pinned module for distribution.

- [ ] **Tailscale device-approval tailnet**: Exercise interactive sign-in waiting on admin-console **Device approval** against a dedicated test tailnet with device approval enabled.
- [ ] **Tailnet global DNS resolvers (`tailnet_upstream`)**: Exercise global resolver forwarding on a live tailnet pushing global DNS servers.
- [ ] **Cross-machine EasyTier exit node & Tailscale TUN subnet overlap**: Run a live two-machine EasyTier exit-node failover check, cross-engine exit switching on **Settings › Exit node**, and a Tailscale TUN network with `accept_routes` against a live tailnet subnet router in the CIDR overlap check.
- [ ] **Certificate renewal across Tailscale account change**: Verify certificate job behavior when signing out and signing in to a different tailnet account on an existing profile.
- [ ] **Helper unattended Tailscale update**: Observe an unattended Tailscale core upgrade executing end-to-end inside a privileged helper when a newer upstream stable release is published (leave production helper identities untouched).
- [ ] **Physical macOS live matrix**: Verify **MyGo build**, **Build here** (both keeping and cleaning build tools), and **Homebrew** Tailscale core flows on physical macOS hardware, plus a live privileged helper Fusion TUN Tailscale exit-node toggle confirming `en0` Wi-Fi default routes remain intact.
- [ ] **Physical Windows/Linux helper Same computer spreading**: Run a live two-computer Privileged Fusion TUN Same computer connection-spreading test in a disposable helper environment without disturbing any production helper service.
- [ ] **Physical Android extended lifecycle**: Run live physical-phone checks for EasyTier instance failure/rollback, in-app Tailscale browser sign-in + default-route exit node, third-party VPN `onRevoke` fallback into Android userspace hub mode, real-AP **Trusted Wi-Fi** / **Wi-Fi only** cellular transitions, Doze wakeups, and 24-hour battery telemetry.

## Open product decisions

- [ ] **Default Independent-mode EasyTier TUN device naming**: Decide whether newly created Independent-mode EasyTier profiles should assign an explicit `etm*` adapter name by default or continue letting upstream `easytier-core` pick `tun0`… (renaming existing profiles' adapters could affect user firewall rules, scripts, or Windows network profiles).
