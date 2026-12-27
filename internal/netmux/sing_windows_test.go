//go:build windows

package netmux

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	sing "github.com/sagernet/sing-tun"
	"golang.org/x/sys/windows"
)

// TestSingWintunModule verifies sing-tun loads the same on-disk Wintun module
// the native backend uses. An embedded NUL fails UTF-16 conversion before the
// Windows adapter creation call. Run in a fresh process beside the staged DLL.
func TestSingWintunModule(t *testing.T) {
	if os.Getenv("ET_TEST_WINTUN_DLL") != "1" {
		t.Skip("requires the packaged Wintun DLL next to the test executable")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(exe), "wintun.dll")
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	var module windows.Handle
	const flags = windows.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT
	if windows.GetModuleHandleEx(flags, name, &module) == nil {
		t.Fatal("Wintun already loaded, run this test in a fresh process")
	}
	_, err = sing.New(sing.Options{Name: "invalid\x00name", MTU: MTU, EXP_ExternalConfiguration: true})
	if !errors.Is(err, syscall.EINVAL) {
		t.Fatalf("expected invalid adapter name after loading the verified DLL: %v", err)
	}
	if err := windows.GetModuleHandleEx(flags, name, &module); err != nil {
		t.Fatalf("sing-tun did not load the packaged Wintun DLL: %v", err)
	}
	native, err := windows.LoadLibraryEx("wintun.dll", 0, windows.LOAD_LIBRARY_SEARCH_APPLICATION_DIR|windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.FreeLibrary(native)
	if native != module {
		t.Fatal("Fusion backends loaded different Wintun modules")
	}
}
