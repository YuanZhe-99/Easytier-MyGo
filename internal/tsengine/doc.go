// Package tsengine runs Tailscale nodes inside the Android app's process
// with Tailscale's tsnet (BSD-3-Clause), one per Tailscale network, each
// on the network's own identity (tailscaled.state) and with a packet
// socket as its network device, whose other end goes to the app's VPN
// (internal/vpnmux). It implements supervisor.TailscaleHost; the desktop
// keeps a separate tailscaled per network and never links this package.
// See doc/en-us/tailscale-upstream.md, "Engine on Android".
package tsengine
