package localapi

import "testing"

// A Tailscale node renamed in the admin console is shown by that name; a
// node with its automatic machine name keeps its own hostname (which the
// interface capitalizes). Regression: the console's name was ignored.
func TestTailnetName(t *testing.T) {
	for _, c := range []struct{ host, dns, want string }{
		{"Intel-NUC11PAHi5", "intel-nuc11pahi5.tail1234.ts.net.", "Intel-NUC11PAHi5"},
		{"Johns-MacBook-Pro.local", "johns-macbook-pro.tail1234.ts.net", "Johns-MacBook-Pro.local"},
		{"John's iPhone", "johns-iphone.tail1234.ts.net", "John's iPhone"},
		{"nas", "nas-2.tail1234.ts.net", "nas"},
		{"Intel-NUC11PAHi5", "living-room.tail1234.ts.net", "living-room"},
		{"localhost", "iphone-15.tail1234.ts.net", "iphone-15"},
		{"nas", "", "nas"},
		{"", "nas.tail1234.ts.net", "nas"},
	} {
		if got := TailnetName(c.host, c.dns); got != c.want {
			t.Errorf("TailnetName(%q, %q) = %q, want %q", c.host, c.dns, got, c.want)
		}
	}
}
