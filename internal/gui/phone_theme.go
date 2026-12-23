package gui

import (
	handset "github.com/YuanZhe-99/MyGo-UI/mobile"
	uitheme "github.com/YuanZhe-99/MyGo-UI/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"
)

// Material Design 3 Expressive geometry of the phone layout, following
// MyApps UI (doc/en-us/gui.md,
// "Phones"), in density-independent pixels.
const (
	m3ListW float32 = 372 // the list pane beside a network

	m3RailW      float32 = 88 // the navigation rail
	m3PillW      float32 = 64 // a navigation item's active indicator
	m3PillH      float32 = 32 //
	m3CardRadius float32 = 20 // cards
	m3TileRadius float32 = 16 // tiles inside a card

	m3Pad      float32 = 16 // a screen's content from its sides
	m3AvatarSz float32 = 44 // a network's round avatar
	m3Badge    float32 = 40 // a list row's round icon
	m3SparkH   float32 = 32 // a slot's sparkline
)

// m3Colors is the Material 3 colour scheme of the phone layout.
type m3Colors uitheme.MaterialColors

// m3Scheme installs both appearances in one window, preserving the static blue fallback.
func m3Scheme(system uitheme.MaterialPalette) m3Colors {
	c := ui.Current()
	light := system.Resolve(uitheme.StaticMaterial(false))
	dark := system.Resolve(uitheme.StaticMaterial(true))
	c.SetThemes(m3Theme(ui.LightTheme(), m3Colors(light)), m3Theme(ui.DarkTheme(), m3Colors(dark)))
	return m3Colors(uitheme.AdaptiveMaterial(light, dark))
}

// m3Theme is MyGo's theme with the scheme's colours, so views shared with
// the desktop (peer rows, the traffic chart, notes) match the phone's.
func m3Theme(base *ui.Theme, mc m3Colors) *ui.Theme {
	r := *base
	r.Dark = mc.Dark
	r.Background = mc.Surface
	r.Surface = mc.SurfaceLow
	r.SurfaceHover = mc.SurfaceHigh
	r.SurfacePressed = mc.SurfaceHighest
	r.Border = mc.OutlineVariant
	r.Text, r.TextMuted = mc.OnSurface, mc.OnSurfaceVariant
	r.Accent, r.AccentHover, r.AccentPressed, r.AccentText = mc.Primary, mc.Primary, mc.Primary, mc.OnPrimary
	r.Selection, r.Focus = mc.Primary.Alpha(0.25), mc.Primary.Alpha(0.55)
	r.Danger, r.Warning, r.Success = mc.Error, mc.Warning, mc.Success
	r.Radius = m3TileRadius
	return &r
}

// m3TopBar is a small top app bar: an optional leading button, the title,
// and trailing actions.
func m3TopBar[V ui.StringValue](mc m3Colors, title V, leading, trailing func()) {
	handset.TopBar(uitheme.MaterialColors(mc), title, leading, trailing)
}

// m3IconButton is a round 48 dp icon button with a ripple.
func m3IconButton(key string, icon *ui.SVG, label string, fg, bg s.Color, onClick func()) {
	handset.IconButton(key, icon, label, fg, bg, onClick)
}

// m3Kind selects a primary, tonal or text action.
type m3Kind = handset.ButtonKind

const (
	m3Filled = handset.Filled
	m3Tonal  = handset.Tonal
	m3Text   = handset.Text
)

// evalStringValue preserves constant labels when building optional subtitles.
func evalStringValue[V ui.StringValue](v V) (fn func() string, constant bool, val string) {
	switch x := any(v).(type) {
	case string:
		return func() string { return x }, true, x
	case func() string:
		return x, false, ""
	case *ui.Signal[string]:
		return x.Get, false, ""
	case *ui.Memo[string]:
		return x.Get, false, ""
	default:
		return func() string { return "" }, true, ""
	}
}

// m3Button draws a pill button of a kind and invokes onClick when tapped.
func m3Button[V ui.StringValue, B ui.BoolValue](mc m3Colors, key string, label V, kind m3Kind, disabled B, onClick func()) {
	handset.Button(uitheme.MaterialColors(mc), key, label, kind, disabled, onClick)
}

// m3Morph returns style attributes that round a button as Expressive does: a
// stadium at rest that squares to 12 dp corners while pressed.
func m3Morph(rest float32) s.Attr {
	return handset.M3Morph(rest)
}

// m3Card is an outlined card, the container of one thing.
func m3Card(mc m3Colors, key string) ui.Element {
	return ui.Column().Key(key).Style(s.Width(s.Fill), s.Padding(m3Pad), s.Gap(12), s.Radius(m3CardRadius), s.Background(mc.SurfaceLow), s.BorderWidth(1), s.BorderColor(mc.OutlineVariant.Alpha(0.6)), s.Overflow(s.Clip))
}

// m3Tile is a filled tile inside a card or a grid.
func m3Tile(mc m3Colors) ui.Element {
	return ui.Column().Style(s.Padding(12, 14), s.Gap(4), s.Radius(m3TileRadius), s.Background(mc.SurfaceContainer))
}

// m3Section is a section's title above its cards, with an optional action
// at its end.
func m3Section(mc m3Colors, key, title string, action func()) {
	ui.Row().Key(key).Style(s.Width(s.Fill), s.MinHeight(40), s.Padding(8, 0, 0, 4), s.Align(s.Center)).Children(func() {
		ui.Text(title).Style(s.FontSize(14), s.FontWeight(600), s.TextColor(mc.PrimaryText), s.Grow(1)).Role(ui.RoleHeading).Level(2)
		if action != nil {
			action()
		}
	})
}

// chipText returns the ink colour paired with col for a chip in mc.
func (mc m3Colors) chipText(col s.Color) s.Color {
	switch col {
	case mc.Success:
		return mc.ChipSuccess
	case mc.Warning:
		return mc.ChipWarning
	case mc.Error:
		return mc.ChipError
	case mc.Primary:
		return mc.ChipPrimary
	default:
		return mc.OnSurfaceVariant
	}
}

// m3Chip is a reactive status chip: a coloured dot and a word on the colour's tint.
func m3Chip[V ui.StringValue](mc m3Colors, text V, col func() s.Color) {
	bgFn := func() s.Color {
		c := col()
		if c == mc.OnSurfaceVariant {
			return mc.SurfaceHigh
		}
		return c.Alpha(0.16)
	}
	fgFn := func() s.Color {
		return mc.chipText(col())
	}
	ui.Row().Style(s.Height(26), s.Padding(0, 10, 0, 10), s.Gap(6), s.Radius(12), s.Background(bgFn), s.Align(s.Center), s.AlignSelf(s.Start), s.NoShrink(true)).Children(func() {
		ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(col), s.NoShrink(true))
		ui.Text(text).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(fgFn), s.SingleLine(true))
	})
}

// m3Avatar is a round avatar holding an icon.
func m3Avatar(icon *ui.SVG, size float32, fg, bg s.Color) {
	ui.Box().Style(s.Width(size), s.Height(size), s.Radius(size/2), s.Background(bg), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Icon(icon).Style(s.Width(size*0.48), s.Height(size*0.48), s.TextColor(fg))
	})
}

// m3ListRow is a row of a list card: a round icon, a title and a
// supporting line, and a chevron when it opens something.
func m3ListRow[T, U ui.StringValue](mc m3Colors, key string, icon *ui.SVG, title T, sub U, opens bool, onClick func()) {
	row := ui.Row().Key(key).Style(s.Width(s.Fill), s.MinHeight(72), s.Padding(12, m3Pad), s.Gap(m3Pad), s.Align(s.Center), s.Overflow(s.Clip)).Label(title)
	if onClick != nil {
		row.OnClick(onClick)
	}
	mobile.Ink(row)
	subFn, subConst, subVal := evalStringValue(sub)
	row.Children(func() {
		m3Avatar(icon, m3Badge, mc.OnSecondaryContainer, mc.SecondaryContainer)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(title).Style(s.FontSize(16), s.TextColor(mc.OnSurface), s.SingleLine(true), s.Ellipsis("…"))
			if subConst {
				if subVal != "" {
					ui.Text(subVal).Style(s.FontSize(14), s.TextColor(mc.OnSurfaceVariant))
				}
			} else {
				ui.Show(func() bool { return subFn() != "" }, func() {
					ui.Text(sub).Style(s.FontSize(14), s.TextColor(mc.OnSurfaceVariant))
				})
			}
		})
		if opens {
			ui.Icon(iconChevronRight).Style(s.Width(20), s.Height(20), s.TextColor(mc.OnSurfaceVariant))
		}
	})
}

// m3SwitchRow is a list row with a reactive switch at its end.
func m3SwitchRow[B ui.BoolValue](mc m3Colors, key string, icon *ui.SVG, title, sub string, get func() bool, disabled B, onChange func(bool)) {
	ui.Row().Key(key).Style(s.Width(s.Fill), s.MinHeight(72), s.Padding(12, m3Pad), s.Gap(m3Pad), s.Align(s.Center)).Children(func() {
		m3Avatar(icon, m3Badge, mc.OnSecondaryContainer, mc.SecondaryContainer)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(title).Style(s.FontSize(16), s.TextColor(mc.OnSurface))
			if sub != "" {
				ui.Text(sub).Style(s.FontSize(14), s.TextColor(mc.OnSurfaceVariant))
			}
		})
		syncMobileSwitch(get, title, onChange).Key(key + "-sw").Disabled(disabled)
	})
}

// m3ListCard is a card holding list rows, divided by inset hairlines.
func m3ListCard(mc m3Colors, key string, rows ...func()) {
	ui.Column().Key(key).Style(s.Width(s.Fill), s.Radius(m3CardRadius), s.Background(mc.SurfaceLow), s.BorderWidth(1), s.BorderColor(mc.OutlineVariant.Alpha(0.6)), s.Overflow(s.Clip)).Children(func() {
		for i, r := range rows {
			if i > 0 {
				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Margin(0, 0, 0, m3Pad*2+m3Badge), s.Background(mc.OutlineVariant.Alpha(0.6)))
			}
			r()
		}
	})
}

// m3Segmented is a segmented button backed by sel: the chosen segment tinted,
// with a check, firing onChange when the user picks another segment.
func m3Segmented(mc m3Colors, key string, sel *ui.Signal[int], onChange func(), labels ...string) {
	parts := ui.SegmentedBase(sel)
	track := parts.Group.Key(key).Style(s.Width(s.Fill), s.Height(40), s.Radius(20), s.BorderWidth(1), s.BorderColor(mc.Outline), s.Overflow(s.Clip))
	if onChange != nil {
		track.OnChange(onChange)
	}
	track.Children(func() {
		for i, label := range labels {
			if i > 0 {
				ui.Box().Style(s.Width(1), s.Height(s.Fill), s.Background(mc.Outline))
			}
			idx := i
			onFn := func() bool { return sel.Get() == idx }
			fgFn := func() s.Color {
				if onFn() {
					return mc.OnSecondaryContainer
				}
				return mc.OnSurface
			}
			seg := parts.Segment().Style(
				s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(s.Fill), s.Padding(0, 12),
				s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.Clip),
				s.When(onFn, s.Background(mc.SecondaryContainer)),
			)
			mobile.Ink(seg)
			seg.Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Show(onFn, func() {
						ui.Icon(iconCheck).Style(s.Width(16), s.Height(16), s.TextColor(mc.OnSecondaryContainer))
					})
					ui.Text(label).Style(s.FontSize(14), s.FontWeight(500), s.TextColor(fgFn), s.SingleLine(true))
				})
			})
		}
	})
}

// m3Field is a labelled text field bound to signal v the width of its column;
// password hides what is typed.
func m3Field(mc m3Colors, key, label string, v *ui.Signal[string], placeholder string, password bool, onChange func()) {
	ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Text(label).Style(s.FontSize(13), s.FontWeight(500), s.TextColor(mc.OnSurfaceVariant))
		in := ui.TextInput(v).Placeholder(placeholder).Password(password)
		el := in.Key(key + "-in").Style(s.Width(s.Fill))
		if onChange != nil {
			el.OnChange(onChange)
		}
	})
}
