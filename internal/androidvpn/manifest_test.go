package androidvpn

import (
	"encoding/json"
	"encoding/xml"
	"os"
	"slices"
	"testing"
)

// TestSessionRecoveryBoundary checks that process recreation adds no exported or bound endpoint.
func TestSessionRecoveryBoundary(t *testing.T) {
	var manifest struct {
		Services []struct {
			Name     string     `xml:"name,attr"`
			Exported string     `xml:"exported,attr"`
			Process  string     `xml:"process,attr"`
			Filters  []struct{} `xml:"intent-filter"`
		} `xml:"application>service"`
	}
	data, err := os.ReadFile("kotlin/src/main/AndroidManifest.xml")
	if err != nil {
		t.Fatal(err)
	}
	if err = xml.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, s := range manifest.Services {
		if s.Name == "com.github.yuanzhe_99.easytier_mygo.internal.androidvpn.VpnSessionService" {
			if s.Exported != "false" || s.Process != "" || len(s.Filters) > 0 {
				t.Errorf("session record escaped the private process: %+v", s)
			}
			return
		}
	}
	t.Fatal("process restart depends on the VPN binding")
}

// TestBootstrapReceiver checks the exported surface and the actions Android can actually route.
func TestBootstrapReceiver(t *testing.T) {
	type name struct {
		Name string `xml:"name,attr"`
	}
	var manifest struct {
		Permissions []name `xml:"uses-permission"`
		Receivers   []struct {
			Name     string `xml:"name,attr"`
			Exported string `xml:"exported,attr"`
			Actions  []name `xml:"intent-filter>action"`
		} `xml:"application>receiver"`
	}
	data, err := os.ReadFile("kotlin/src/main/AndroidManifest.xml")
	if err != nil {
		t.Fatal(err)
	}
	if err := xml.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	var app struct {
		Android struct{ Permissions []string }
	}
	config, err := os.ReadFile("../../mygo.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(config, &app); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(manifest.Permissions, name{"android.permission.RECEIVE_BOOT_COMPLETED"}) || !slices.Contains(app.Android.Permissions, "RECEIVE_BOOT_COMPLETED") {
		t.Error("missing boot permission")
	}
	for _, r := range manifest.Receivers {
		if r.Name != "com.github.yuanzhe_99.easytier_mygo.internal.androidvpn.VpnBootstrapReceiver" {
			continue
		}
		if r.Exported != "false" || len(r.Actions) != 2 || !slices.Contains(r.Actions, name{"android.intent.action.BOOT_COMPLETED"}) || !slices.Contains(r.Actions, name{"android.intent.action.MY_PACKAGE_REPLACED"}) {
			t.Fatalf("unsafe or incomplete receiver: %+v", r)
		}
		return
	}
	t.Fatal("no receiver for boot and app replacement")
}
