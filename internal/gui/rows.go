package gui

import (
	"github.com/YuanZhe-99/MyGo-UI/forms"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Layout of the pages built from rows: Settings, the editor and a
// disconnected network's summary.
const (
	pageColumnW   float32 = 720 // a page's column, at most
	sizePageTitle float32 = 20  // its title
	listRadius    float32 = 12  // a list of rows
	tileSize      float32 = 32  // the tile a row starts with
	rowControlW   float32 = 260 // a field on a row's right
	hourSelectW   float32 = 120 // an hour of the day on a row
)

// pageColumn is a page's body: it scrolls, its column centred and no
// wider than maxW.
func pageColumn(key string, maxW float32, body func()) {
	forms.PageColumn(key, maxW, body)
}

// pageIntro is a page's title and its one sentence on what it is for.
func pageIntro(title, about string) {
	ui.Text(title).Style(s.FontSize(sizePageTitle), s.FontWeight(s.Bold), s.Margin(14, 0, 0, 0))
	if about != "" {
		ui.Text(about).Style(s.TextColor(s.Palette.TextMuted), s.Margin(4, 0, 0, 0))
	}
}

// rows keeps the shared row builder and search binding together on each page.
type rows = forms.Rows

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
