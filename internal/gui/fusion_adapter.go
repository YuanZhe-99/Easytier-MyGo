package gui

import (
	"slices"
	"strings"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// adapterDraft keeps unsaved input across connection and network status updates.
type adapterDraft struct {
	saved                  localapi.FusionAdapter
	backend, stack, manual *ui.Signal[int]
	ip4, ip6               *ui.Signal[string]
}

// newAdapterDraft initializes the chooser from the persisted preference, not the current lease.
func newAdapterDraft(s localapi.FusionAdapter) *adapterDraft {
	backend, manual := 0, 0
	if s.Backend == "sing-tun" {
		backend = 1
	}
	if s.IPv4 != "" || s.IPv6 != "" {
		manual = 1
	}
	stack := max(0, slices.Index([]string{"gvisor", "system", "mixed"}, s.Stack))
	return &adapterDraft{saved: s, backend: ui.NewSignal(backend), stack: ui.NewSignal(stack), manual: ui.NewSignal(manual), ip4: ui.NewSignal(s.IPv4), ip6: ui.NewSignal(s.IPv6)}
}

// selection reads a complete adapter choice for a single transactional settings request.
func (d *adapterDraft) selection(stacks []string) localapi.FusionAdapter {
	s := localapi.FusionAdapter{Backend: "native", Stack: "gvisor"}
	if d.backend.Peek() == 1 {
		s.Backend = "sing-tun"
		if i := d.stack.Peek(); i >= 0 && i < len(stacks) {
			s.Stack = stacks[i]
		}
	}
	if d.manual.Peek() == 1 {
		s.IPv4 = strings.TrimSpace(d.ip4.Peek())
		s.IPv6 = strings.TrimSpace(d.ip6.Peek())
	}
	return s
}

// fusionAdapterRows offers only the stacks supported by the connected helper.
func (a *App) fusionAdapterRows(r *rows, d *adapterDraft, st *localapi.FusionStatus, disabled bool) {
	labels := []string{L.FusionGVisor(), L.FusionSystem(), L.FusionMixed()}
	r.Section("fusion-adapter", L.FusionAdapterTitle(), nil, func(r *rows) {
		if st.Warning != "" {
			r.Row("fusion-warning", iconAlert, L.FusionAdapterWarning(), "", nil)
		}
		r.Row("fusion-device", iconNetwork, L.FusionDevice(), "", func() {
			ui.Segmented(d.backend, L.FusionNative(), L.FusionSing()).Key("fusion-backend").Disabled(disabled)
		})
		r.Row("fusion-stack", iconSplit, L.FusionStack(), "", func() {
			ui.Dynamic(func() {
				if d.backend.Get() == 1 && len(st.SingStacks) > 1 {
					ui.Segmented(d.stack, labels[:min(len(labels), len(st.SingStacks))]...).Key("fusion-stacks").Disabled(disabled)
				} else {
					ui.Text(labels[0])
				}
			})
		})
		r.Row("fusion-address", iconGlobe, L.FusionAddress(), L.FusionAddressHint(), func() {
			ui.Segmented(d.manual, L.FusionAuto(), L.FusionManual()).Key("fusion-address-mode").Disabled(disabled)
		})
		ui.Show(func() bool { return d.manual.Get() == 1 }, func() {
			fields := rows{Focus: r.Focus, Count: 1}
			fields.Row("fusion-v4", iconNetwork, L.FieldIPv4(), L.FusionAddressHelp(), func() {
				ui.TextInput(d.ip4).Key("fusion-ipv4").Label(L.FieldIPv4()).Placeholder("172.29.253.1").Disabled(disabled).Style(style.Width(rowControlW))
			})
			fields.Row("fusion-v6", iconNetwork, L.FusionIPv6(), "", func() {
				ui.TextInput(d.ip6).Key("fusion-ipv6").Label(L.FusionIPv6()).Placeholder("fd42:9ada:7b6c::1").Disabled(disabled).Style(style.Width(rowControlW))
			})
			ui.Show(func() bool { return d.backend.Get() == 1 && d.stack.Get() > 0 && len(st.SingStacks) > 1 }, func() {
				ui.Text(L.FusionPairHelp()).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted), style.Padding(8))
			})
		})
		r.Row("fusion-apply", iconLink, L.FusionRestart(), "", func() {
			ui.Button(L.ActionSaveApply()).Key("fusion-adapter-save").Disabled(func() bool {
				manual := d.manual.Get() == 1
				return disabled || manual && (strings.TrimSpace(d.ip4.Get()) == "" || strings.TrimSpace(d.ip6.Get()) == "")
			}).OnClick(func() {
				choice := d.selection(st.SingStacks)
				a.setFusionSettings(func(s *localapi.Settings) { s.FusionAdapter = choice })
			})
		})
	})
}
