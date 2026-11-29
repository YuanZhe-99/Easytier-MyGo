package gui

import (
	"testing"
	"unsafe"
)

// TestShellExecuteInfoSize guards the Win32 SHELLEXECUTEINFOW struct layout
// passed to ShellExecuteExW (112 bytes on 64-bit Windows, 60 on 32-bit).
func TestShellExecuteInfoSize(t *testing.T) {
	want := uintptr(112)
	if unsafe.Sizeof(uintptr(0)) == 4 {
		want = 60
	}
	if got := unsafe.Sizeof(shellExecuteInfo{}); got != want {
		t.Fatalf("sizeof(shellExecuteInfo) = %d, want %d", got, want)
	}
}
