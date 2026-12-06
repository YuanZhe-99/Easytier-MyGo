package main

import "testing"

// TestStartupWindowState verifies that Android never creates the main window
// hidden (which skips Navigation.show and causes a blank cold start) while
// starting GUI visibility false so headless launches remain zero-idle, and that
// desktop platforms follow desktopHidden unchanged.
func TestStartupWindowState(t *testing.T) {
	cases := []struct {
		name               string
		goos               string
		desktopHidden      bool
		wantWindowHidden   bool
		wantInitialVisible bool
	}{
		{"android_normal", "android", false, false, false},
		{"android_desktop_hidden", "android", true, false, false},
		{"linux_shown", "linux", false, false, true},
		{"linux_hidden", "linux", true, true, false},
		{"windows_shown", "windows", false, false, true},
		{"windows_hidden", "windows", true, true, false},
		{"darwin_shown", "darwin", false, false, true},
		{"darwin_hidden", "darwin", true, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotHidden, gotVisible := startupWindowState(tc.goos, tc.desktopHidden)
			if gotHidden != tc.wantWindowHidden || gotVisible != tc.wantInitialVisible {
				t.Fatalf("startupWindowState(%q, %v) = (%v, %v), want (%v, %v)",
					tc.goos, tc.desktopHidden, gotHidden, gotVisible, tc.wantWindowHidden, tc.wantInitialVisible)
			}
		})
	}
}
