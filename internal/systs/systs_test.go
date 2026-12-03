package systs

import "testing"

func TestDpkgVersion(t *testing.T) {
	status := "Package: tailscale-archive-keyring\nStatus: install ok installed\nVersion: 1.35.181\n\n" +
		"Package: tailscale\nStatus: install ok installed\nPriority: optional\nVersion: 1.106.3\nArchitecture: arm64\n\n" +
		"Package: removed\nStatus: deinstall ok config-files\nVersion: 2.0\n"
	for _, tc := range []struct{ pkg, want string }{
		{"tailscale", "1.106.3"},
		{"removed", ""}, // configuration left, program removed
		{"absent", ""},
	} {
		if got := dpkgVersion(status, tc.pkg); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.pkg, got, tc.want)
		}
	}
}

func TestPlistVersion(t *testing.T) {
	p := "<dict>\n\t<key>CFBundleName</key>\n\t<string>Tailscale</string>\n\t<key>CFBundleShortVersionString</key>\n\t<string>1.106.3</string>\n</dict>"
	if got := plistVersion(p); got != "1.106.3" {
		t.Fatalf("got %q", got)
	}
	if got := plistVersion("<dict></dict>"); got != "" {
		t.Fatalf("got %q for none", got)
	}
}

func TestCellarVersion(t *testing.T) {
	for path, want := range map[string]string{
		"/opt/homebrew/Cellar/tailscale/1.90.0/bin/tailscaled":      "1.90.0",
		"/usr/local/Cellar/tailscale/1.88.3_1/bin/tailscaled":       "1.88.3", // Homebrew's revision dropped
		"/opt/homebrew/Cellar/tailscale-beta/1.91.0/bin/tailscaled": "",
		"/usr/local/bin/tailscaled":                                 "", // installed by hand
	} {
		if got := cellarVersion(path); got != want {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
}

// TestAppExtension: the app's extensions are told apart from the
// tailscaled processes managed networks run, which share no name with them.
func TestAppExtension(t *testing.T) {
	for comm, want := range map[string]bool{
		"IPNExtension":     true,
		"io.tailscale.ipn": true,  // the standalone system extension, cut to 16 bytes
		"Tailscale":        false, // the app's window, up even while disconnected
		"tailscaled":       false,
	} {
		if got := appExtension(comm); got != want {
			t.Errorf("%s: got %v, want %v", comm, got, want)
		}
	}
}
