package gui

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Layout of the pages built from rows: Settings, the editor and a
// disconnected network's summary.
const (
	pageColumnW   float32 = 720 // a page's column, at most
	sizePageTitle float32 = 20  // its title
	listRadius    float32 = 12  // a list of rows
	rowMinH       float32 = 54  // a row
	tileSize      float32 = 32  // the tile a row starts with
	rowControlW   float32 = 260 // a field on a row's right
	rowWordsMinW  float32 = 150 // a row's words, at least, before its control wraps
	narrowW       float32 = 600 // below this window width rows wrap (phones)
	hourSelectW   float32 = 120 // an hour of the day on a row
	blockIndent   float32 = 62  // a block under its row, lined up with the row's words
)

// pageColumn is a page's body: it scrolls, its column centred and no
// wider than maxW.
func pageColumn(key string, maxW float32, body func()) {
	ui.ScrollView().Key(key).Style(s.Grow(1), s.Width(s.Fill), s.Padding(4, 24, 24, 24), s.Align(s.Center)).Children(func() {
		ui.Column().Key(key+"-col").Style(s.Width(s.Fill), s.MaxWidth(maxW)).Children(body)
	})
}

// pageIntro is a page's title and its one sentence on what it is for.
func pageIntro(title, about string) {
	ui.Text(title).Style(s.FontSize(sizePageTitle), s.FontWeight(s.Bold), s.Margin(14, 0, 0, 0))
	if about != "" {
		ui.Text(about).Style(s.TextColor(s.Palette.TextMuted), s.Margin(4, 0, 0, 0))
	}
}

// rows adds a list's rows, a line between each; focus, when set, tells
// which row or section is the setting a search leads to (Settings), to
// scroll it into view and highlight it.
type rows struct {
	n     int
	focus *ui.Signal[settingsFocus]
}

// bindFocus attaches reactive search-hit scroll-into-view (and tint when
// tint is true) to el for title.
func (r *rows) bindFocus(el ui.Element, title string, tint bool) {
	if r.focus == nil {
		return
	}
	focus := r.focus
	if tint {
		el.Style(s.When(func() bool {
			f := focus.Get()
			return f.title == title && time.Now().Before(f.until)
		}, s.Background(s.Palette.Accent.Alpha(0.1))))
	}
	var lastUntil time.Time
	ui.Watch(focus.Get, func(f, _ settingsFocus) {
		if f.title == title && !f.until.Equal(lastUntil) && time.Now().Before(f.until) {
			lastUntil = f.until
			el.ScrollIntoView(ui.ScrollIntoViewOptions{})
		}
	})
}

// section is a titled group of rows: its muted head with aside on the
// right (a note or a button; nil for none), then its rows in one rounded
// list.
func (r *rows) section(key, title string, aside func(), body func(r *rows)) {
	head := ui.Row().Key(key+"-head").Style(s.Width(s.Fill), s.MinHeight(28), s.Align(s.Center), s.Padding(18, 4, 8, 4), s.Gap(gap))
	r.bindFocus(head, title, false)
	head.Children(func() {
		ui.Text(title).Style(s.FontSize(sizeSmall), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted), s.Grow(1))
		if aside != nil {
			aside()
		}
	})
	r.list(key, body)
}

// list is a section's rounded list of rows without its head (a dialog
// whose title already says what the rows are).
func (r *rows) list(key string, body func(r *rows)) {
	bg := s.LightDark(s.Palette.Background, s.Palette.Surface)
	ui.Column().Key(key).Style(s.Width(s.Fill), s.Radius(listRadius), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Background(bg), s.Overflow(s.Clip)).Children(func() {
		body(&rows{focus: r.focus})
	})
}

// line draws the line above every row but the first.
func (r *rows) line() {
	if r.n > 0 {
		ui.Box().Style(s.Height(1), s.Width(s.Fill), s.NoShrink(true), s.Background(s.Palette.Border))
	}
	r.n++
}

// row is one setting: its icon in a tile (nil for none), its title, one
// sentence (muted unless col is set), and its control on the right (nil
// for none).
func (r *rows) row(key string, icon *ui.SVG, title, about string, control func()) {
	r.rowIn(key, icon, title, about, s.Color{}, control)
}

// rowIn is row with its sentence in col. In a narrow window (a phone) a
// control that does not fit beside the words wraps onto a line of its own
// (a field), while a small one (a switch) stays at the end.
func (r *rows) rowIn(key string, icon *ui.SVG, title, about string, col s.Color, control func()) {
	c := ui.Current()
	r.line()
	narrow := func() bool { return c.Size().Get().Width < narrowW }
	e := ui.Row().Key(key).Style(s.Width(s.Fill), s.MinHeight(rowMinH), s.Padding(9, 16), s.Gap(14), s.Align(s.Center), s.Wrap(narrow))
	r.bindFocus(e, title, true)
	e.Children(func() {
		if icon != nil {
			ui.Box().Style(s.Width(tileSize), s.Height(tileSize), s.NoShrink(true), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.Background(tileBackground())).Children(func() {
				ui.Icon(icon).Style(s.Width(navIconSize), s.Height(navIconSize), s.TextColor(s.Palette.TextMuted))
			})
		}
		ui.Column().Style(s.Dynamic(func() s.Attr {
			if narrow() {
				return s.Of(s.Grow(1), s.MinWidth(rowWordsMinW), s.Basis(0), s.Gap(2))
			}
			return s.Of(s.Grow(1), s.MinWidth(0), s.Gap(2))
		})).Children(func() {
			ui.Text(title).Style(s.FontWeight(500))
			if about != "" {
				if col.A == 0 {
					col = s.Palette.TextMuted
				}
				ui.Text(about).Style(s.FontSize(sizeSmall), s.TextColor(col))
			}
		})
		if control == nil {
			return
		}
		ui.Row().Style(s.Dynamic(func() s.Attr {
			if narrow() {
				return s.Of(s.Grow(1), s.Justify(s.End), s.Align(s.Center), s.Gap(8))
			}
			return s.Of(s.Align(s.Center), s.Gap(8), s.NoShrink(true))
		})).Children(control)
	})
}

// block is free content under the row before it, lined up with its words:
// a text area, a list, a form.
func (r *rows) block(key string, body func()) {
	ui.Column().Key(key).Style(s.Width(s.Fill), s.Padding(0, 16, 14, blockIndent), s.Gap(8)).Children(body)
}

// callout is a tinted strip with an icon, words and actions: in the accent
// for something to decide, in the warning color for a problem.
func callout(key string, tone s.Color, icon *ui.SVG, msg string, actions func()) {
	ui.Row().Key(key).Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(10, 12, 10, 14), s.Radius(10), s.BorderWidth(1), s.BorderColor(tone), s.Background(tone.Alpha(0.1)), s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Icon(icon).Style(s.Width(navIconSize), s.Height(navIconSize), s.TextColor(tone))
		ui.Text(msg).Style(s.Grow(1), s.MinWidth(0))
		if actions != nil {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(actions)
		}
	})
}
