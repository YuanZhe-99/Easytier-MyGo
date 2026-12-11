package dnsmanager

import (
	"net/netip"
	"slices"
	"testing"
)

// TestRegistryDropsInvalidLegacyZone guards against malicious tld_dns_zone
// values (such as "../../etc/cron.d/pwn" or "--flag") reaching system DNS
// adapters (especially macOS /etc/resolver/<zone> file writes as root).
func TestRegistryDropsInvalidLegacyZone(t *testing.T) {
	r := NewRegistry("", nil)
	for _, badZone := range []string{"../../etc/evil", "../pwn", "/etc/passwd", `..\..\evil`, "--default-route", "a/b.net", "bad space"} {
		r.Set(Source{
			Network:    "n1",
			Label:      "home",
			LegacyZone: badZone,
			Hosts:      []Host{{Name: "box", IPv4: netip.MustParseAddr("10.0.0.1")}},
		})
		tbl := r.Table()
		if slices.Contains(tbl.Zones, badZone) {
			t.Errorf("invalid LegacyZone %q entered Table.Zones: %v", badZone, tbl.Zones)
		}
		if slices.Contains(tbl.legacyZones, badZone) {
			t.Errorf("invalid LegacyZone %q entered legacyZones: %v", badZone, tbl.legacyZones)
		}
	}
}
