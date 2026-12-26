package supervisor

import (
	"slices"
	"testing"
)

func TestClassifyWintunDevNode(t *testing.T) {
	cases := []struct {
		name    string
		inst    string
		hwids   []string
		cr      uint32
		status  uint32
		problem uint32
		want    wintunNodeClass
	}{
		{
			name:   "healthy active SWD Wintun (Fusion/EasyTier/Tailscale) untouched",
			inst:   `SWD\WINTUN\{A1B2C3D4-0000-0000-0000-000000000001}`,
			hwids:  []string{"Wintun"},
			cr:     cmCRSuccess,
			status: dnStarted,
			want:   wintunNodeHealthyActive,
		},
		{
			name:   "healthy active ROOT\\NET Wintun untouched",
			inst:   `ROOT\NET\0001`,
			hwids:  []string{"Wintun"},
			cr:     cmCRSuccess,
			status: dnStarted,
			want:   wintunNodeHealthyActive,
		},
		{
			name:    "broken SWD Wintun CM_PROB_FAILED_ADD (0x1F) removed",
			inst:    `SWD\WINTUN\{A1B2C3D4-0000-0000-0000-000000000002}`,
			hwids:   []string{"Wintun"},
			cr:      cmCRSuccess,
			status:  dnHasProblem,
			problem: cmProbFailedAdd,
			want:    wintunNodeBroken,
		},
		{
			name:    "broken ROOT\\NET Wintun CM_PROB_FAILED_ADD (0x1F) matched by Hardware ID",
			inst:    `ROOT\NET\0004`,
			hwids:   []string{"Wintun"},
			cr:      cmCRSuccess,
			status:  dnHasProblem,
			problem: cmProbFailedAdd,
			want:    wintunNodeBroken,
		},
		{
			name:    "broken SWD Wintun CM_PROB_FAILED_START (0x0A) removed",
			inst:    `SWD\WINTUN\{A1B2C3D4-0000-0000-0000-000000000003}`,
			hwids:   []string{"Wintun"},
			cr:      cmCRSuccess,
			status:  dnHasProblem,
			problem: cmProbFailedStart,
			want:    wintunNodeBroken,
		},
		{
			name:    "broken SWD Wintun CM_PROB_DISABLED (0x16) removed",
			inst:    `SWD\WINTUN\{A1B2C3D4-0000-0000-0000-000000000004}`,
			hwids:   []string{"Wintun"},
			cr:      cmCRSuccess,
			status:  dnHasProblem,
			problem: cmProbDisabled,
			want:    wintunNodeBroken,
		},
		{
			name:    "user-disabled legacy ROOT\\NET Wintun (0x16) untouched",
			inst:    `ROOT\NET\0005`,
			hwids:   []string{"Wintun"},
			cr:      cmCRSuccess,
			status:  dnHasProblem,
			problem: cmProbDisabled,
			want:    wintunNodeIgnore,
		},
		{
			name:    "phantom SWD Wintun CM_PROB_PHANTOM (0x2D) removed",
			inst:    `SWD\WINTUN\{A1B2C3D4-0000-0000-0000-000000000005}`,
			hwids:   []string{"Wintun"},
			cr:      cmCRSuccess,
			status:  dnHasProblem,
			problem: cmProbPhantom,
			want:    wintunNodeBroken,
		},
		{
			name:  "non-present SWD Wintun CR_NO_SUCH_DEVNODE removed",
			inst:  `SWD\WINTUN\{A1B2C3D4-0000-0000-0000-000000000006}`,
			hwids: []string{"Wintun"},
			cr:    cmCRNoSuchDevnode,
			want:  wintunNodeBroken,
		},
		{
			name:  "non-present legacy ROOT\\NET Wintun untouched",
			inst:  `ROOT\NET\0006`,
			hwids: []string{"Wintun"},
			cr:    cmCRNoSuchDevnode,
			want:  wintunNodeIgnore,
		},
		{
			name:    "unrelated physical NIC with 0x1F untouched",
			inst:    `PCI\VEN_8086&DEV_15F3\0001`,
			hwids:   []string{`PCI\VEN_8086&DEV_15F3`},
			cr:      cmCRSuccess,
			status:  dnHasProblem,
			problem: cmProbFailedAdd,
			want:    wintunNodeIgnore,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyWintunDevNode(tc.inst, tc.hwids, tc.cr, tc.status, tc.problem); got != tc.want {
				t.Fatalf("classifyWintunDevNode(%q, %v, 0x%x, 0x%x, 0x%x) = %v, want %v",
					tc.inst, tc.hwids, tc.cr, tc.status, tc.problem, got, tc.want)
			}
		})
	}
}

func TestIsWintunSetupError(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{
			text: `2026-12-26T07:44:00Z ERROR wintun::log: WinTun: Failed to setup adapter (problem code: 0x1F, ntstatus: 0xC00002F0): The system cannot find the file specified. (Code 0x00000002)`,
			want: true,
		},
		{
			text: `ERROR CORE::INSTANCE: tun device error err=rust tun error Failed to create adapter`,
			want: true,
		},
		{
			text: `create Fusion TUN: Error creating interface: The system cannot find the file specified.`,
			want: true,
		},
		{
			text: `wintun adapter failed with ntstatus 0xC00002F0`,
			want: true,
		},
		{
			text: `connection refused dialing peer`,
			want: false,
		},
		{
			text: "",
			want: false,
		},
	}
	for _, tc := range cases {
		if got := IsWintunSetupError(tc.text); got != tc.want {
			t.Errorf("IsWintunSetupError(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

func TestResolveWindowsServiceImagePath(t *testing.T) {
	const winDir = `C:\Windows`
	cases := []struct {
		raw  string
		want string
	}{
		{`\SystemRoot\System32\drivers\wintun.sys`, `C:\Windows\System32\drivers\wintun.sys`},
		{`System32\DriverStore\FileRepository\wintun.inf_amd64_abcdef\wintun.sys`, `C:\Windows\System32\DriverStore\FileRepository\wintun.inf_amd64_abcdef\wintun.sys`},
		{`\??\C:\Windows\System32\drivers\wintun.sys`, `C:\Windows\System32\drivers\wintun.sys`},
		{`%SystemRoot%\System32\drivers\wintun.sys`, `C:\Windows\System32\drivers\wintun.sys`},
		{"", ""},
	}
	for _, tc := range cases {
		if got := resolveWindowsServiceImagePath(tc.raw, winDir); got != tc.want {
			t.Errorf("resolveWindowsServiceImagePath(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestParsePnputilWintunOEMs(t *testing.T) {
	t.Run("English output matches only WireGuard LLC wintun.inf", func(t *testing.T) {
		out := `Microsoft PnP Utility

Published Name:     oem12.inf
Original Name:      wintun.inf
Provider Name:      WireGuard LLC
Class Name:         Net
Driver Version:     10/14/2021 0.14.0.0

Published Name:     oem19.inf
Original Name:      e1d68x64.inf
Provider Name:      Intel
Class Name:         Net

Published Name:     oem25.inf
Original Name:      wintun.inf
Provider Name:      ThirdParty Vendor
Class Name:         Net

Published Name:     oem42.inf
Original Name:      WINTUN.INF
Provider Name:      WireGuard LLC
Class Name:         Net
`
		got := parsePnputilWintunOEMs(out)
		want := []string{"oem12.inf", "oem42.inf"}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("Simplified Chinese output", func(t *testing.T) {
		out := `Microsoft PnP 工具

发布名称:             oem37.inf
原始名称:             wintun.inf
提供程序名称:         WireGuard LLC
类名:                 Net
签名者名称:           Microsoft Windows Hardware Compatibility Publisher

发布名称:             oem38.inf
原始名称:             tap0901.inf
提供程序名称:         TAP-Windows Provider V9
`
		got := parsePnputilWintunOEMs(out)
		want := []string{"oem37.inf"}
		if !slices.Equal(got, want) {
			t.Fatalf("zh-CN got %v, want %v", got, want)
		}
	})

	t.Run("Japanese output with full-width colon", func(t *testing.T) {
		out := `Microsoft PnP ユーティリティ

公開名：        oem9.inf
元の名前：      wintun.inf
プロバイダー名：WireGuard LLC
クラス名：      Net
`
		got := parsePnputilWintunOEMs(out)
		want := []string{"oem9.inf"}
		if !slices.Equal(got, want) {
			t.Fatalf("ja got %v, want %v", got, want)
		}
	})

	t.Run("rejects malformed OEM filenames", func(t *testing.T) {
		out := `
Published Name:     oem12.inf & calc.exe
Original Name:      wintun.inf
Provider Name:      WireGuard LLC
`
		if got := parsePnputilWintunOEMs(out); len(got) != 0 {
			t.Fatalf("accepted invalid OEM name: %v", got)
		}
	})
}
