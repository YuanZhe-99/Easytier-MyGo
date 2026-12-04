//go:build linux

package vpnmux

import (
	"net/netip"
	"syscall"
	"testing"
)

func pair(t *testing.T) (mine, theirs int) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(fds[1]) })
	return fds[0], fds[1]
}

func pfx(s ...string) []netip.Prefix {
	var out []netip.Prefix
	for _, x := range s {
		out = append(out, netip.MustParsePrefix(x))
	}
	return out
}

// Packets go to the network with the longest matching range; the
// interface's configuration follows the networks and the DNS.
func TestRoutingAndConfig(t *testing.T) {
	m := New(nil)
	var got []Config
	m.OnChange(func(c Config) { got = append(got, c) })
	a, _ := pair(t)
	b, _ := pair(t)
	m.Attach("et", a)
	m.Attach("ts", b)
	m.SetRanges("et", pfx("10.144.9.10/24"), pfx("10.144.9.0/24", "192.168.1.0/24"))
	m.SetRanges("ts", pfx("100.101.102.103/10"), pfx("100.64.0.0/10", "192.168.1.128/25"))
	for dst, want := range map[string]string{"10.144.9.1": "et", "192.168.1.5": "et", "192.168.1.200": "ts", "100.70.1.1": "ts", "8.8.8.8": ""} {
		n := m.lookup(netip.MustParseAddr(dst))
		name := ""
		if n != nil {
			name = n.id
		}
		if name != want {
			t.Errorf("%s went to %q, want %q", dst, name, want)
		}
	}
	m.SetDNS("127.0.0.1:5353", []string{"et.mygo.internal"})
	c := m.Config()
	if c.DNS != DNSAddr || len(c.Addresses) != 2 || c.Routes[len(c.Routes)-1] != netip.PrefixFrom(DNSAddr, 32) {
		t.Fatalf("config: %+v", c)
	}
	m.SetDNS("127.0.0.1:5353", []string{"et.mygo.internal"}) // no change
	n := len(got)
	m.Detach("ts")
	m.Detach("et")
	if len(got) != n+2 || !got[len(got)-1].Empty() || got[len(got)-1].DNS.IsValid() {
		t.Fatalf("changes after detach: %+v", got[n:])
	}
}
