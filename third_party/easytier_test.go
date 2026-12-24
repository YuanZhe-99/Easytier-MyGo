package third_party

import "testing"

// TestManifestCoversShippedPlatforms: every platform we ship has a pinned,
// checksummed asset, and the bundled tag is among the tested ones.
func TestManifestCoversShippedPlatforms(t *testing.T) {
	m, err := EasyTier()
	if err != nil {
		t.Fatal(err)
	}
	if !m.IsTested(m.Bundled, "linux") || !m.IsTested(m.Bundled, "windows") || !m.IsTested(m.Bundled, "darwin") {
		t.Fatalf("bundled %s is not tested on all desktop OSes (tested=%v byOS=%v)", m.Bundled, m.Tested, m.TestedByOS)
	}
	if androidTag := m.BundledFor("android"); androidTag != "v2.7.2" || !m.IsTested(androidTag, "android") {
		t.Fatalf("android bundled = %q (tested=%v), want v2.7.2 tested", androidTag, m.IsTested(androidTag, "android"))
	}
	if got := m.SourceFor("android"); got != "https://github.com/EasyTier/EasyTier/tree/v2.7.2" {
		t.Fatalf("android source = %q", got)
	}
	for _, goos := range []string{"linux", "darwin", "android"} {
		if !m.IsTested("v2.7.1", goos) {
			t.Errorf("v2.7.1 should be marked tested on %s", goos)
		}
	}
	if m.IsTested("v2.7.1", "windows") {
		t.Errorf("v2.7.1 should remain untested on windows")
	}
	for _, goos := range []string{"linux", "windows", "darwin"} {
		for _, goarch := range []string{"amd64", "arm64"} {
			a, ok := m.Assets[Platform(goos, goarch)]
			if !ok || len(a.SHA256) != 64 || a.URL == "" {
				t.Errorf("%s/%s: asset %+v", goos, goarch, a)
			}
		}
	}
}

func TestEasyTierPlatformName(t *testing.T) {
	for in, want := range map[[2]string]string{
		{"linux", "amd64"}:   "linux-x86_64",
		{"linux", "arm64"}:   "linux-aarch64",
		{"darwin", "arm64"}:  "macos-aarch64",
		{"windows", "arm64"}: "windows-arm64",
	} {
		if got, _ := EasyTierPlatformName(in[0], in[1]); got != want {
			t.Errorf("%v = %q, want %q", in, got, want)
		}
	}
	if _, ok := EasyTierPlatformName("freebsd", "amd64"); ok {
		t.Error("unsupported OS accepted")
	}
}
