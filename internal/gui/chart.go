package gui

import (
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// chartWindows are the selectable spans of the traffic chart.
var chartWindows = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute}

// niceSteps are the top values the vertical axis snaps to (×1024ⁿ).
var niceSteps = []float64{1, 2, 4, 8, 16, 32, 64, 128, 256, 512}

// axisTop picks the vertical scale's top for a peak: the next "nice"
// 1024-based value above it, so the axis reads 64 KB/s, 128 KB/s, …
func axisTop(peak float64) float64 {
	if peak <= 0 || math.IsNaN(peak) {
		return 1024
	}
	unit := 1.0
	for peak > unit*1024 {
		unit *= 1024
	}
	for _, s := range niceSteps {
		if s*unit >= peak {
			return s * unit
		}
	}
	return 1024 * unit
}

type trafficChartData struct {
	pts []localapi.TrafficPoint
	xs  []float32
	rx  []float32
	tx  []float32
	yt  []chart.Tick
	xt  []chart.Tick
}

func describeTrafficPt(p localapi.TrafficPoint) string {
	if p.Gap {
		return L.ChartGap(p.Time.Format("15:04:05"))
	}
	return L.ChartPoint(p.Time.Format("15:04:05"), formatRate(p.Rx), formatRate(p.Tx))
}

// trafficChart draws download and upload over the chosen window: areas
// with a monotone line, breaks for gaps, a hover read-out.
// Inputs: id is the network ID whose traffic slice in App.traffic is plotted.
func (a *App) trafficChart(id string) {
	sig := a.sig
	k := tok()
	data := ui.NewMemoFunc(func() trafficChartData {
		_ = sig.trafficVer.Get()
		w5 := sig.window5m.Get()
		span := chartWindows[w5]
		a.mu.Lock()
		all := slices.Clone(a.traffic[id])
		a.mu.Unlock()

		end := time.Now()
		if len(all) > 0 && all[len(all)-1].Time.After(end) {
			end = all[len(all)-1].Time
		}
		start := end.Add(-span)
		var pts []localapi.TrafficPoint
		peak := 0.0
		for _, p := range all {
			if p.Time.Before(start) {
				continue
			}
			pts = append(pts, p)
			if !p.Gap {
				peak = max(peak, p.Rx, p.Tx)
			}
		}
		top := axisTop(peak)
		x := chart.NewTime(start, end)
		y := chart.NewLinear(0, top)
		y.Format = func(v float64) string { return formatRate(v) }
		yt := []chart.Tick{{At: 0, Value: 0, Label: formatRate(0)}, {At: 0.5, Value: top / 2, Label: formatRate(top / 2)}, {At: 1, Value: top, Label: formatRate(top)}}
		xt := x.Ticks(4)

		n := len(pts)
		xs := make([]float32, n)
		rx := make([]float32, n)
		tx := make([]float32, n)
		nan := float32(math.NaN())
		for i, p := range pts {
			xs[i] = x.At(p.Time)
			if p.Gap {
				rx[i], tx[i] = nan, nan
				continue
			}
			rx[i], tx[i] = y.At(p.Rx), y.At(p.Tx)
		}
		return trafficChartData{pts: pts, xs: xs, rx: rx, tx: tx, yt: yt, xt: xt}
	}, nil)

	var latest trafficChartData
	readout := func() string {
		d := data.Get()
		if i := sig.chartSel.Get(); i >= 0 && i < len(d.pts) {
			return describeTrafficPt(d.pts[i])
		}
		if a.phoneLayout() {
			return L.PhoneChartHint()
		}
		return L.ChartHint()
	}
	ui.Text(readout).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted))
	label := func(side chart.Side, tick chart.Tick) {
		ui.Text(tick.Label).Style(style.NoWrap(true), style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted))
	}
	axes := chart.Axes{
		Ticks: func(side chart.Side) []chart.Tick {
			d := data.Get()
			switch side {
			case chart.Left:
				return d.yt
			case chart.Bottom:
				return d.xt
			}
			return nil
		},
		Label: label,
		Gap:   8,
	}
	chart.Plot(axes, func(area ui.Element) {
		ui.Effect(func() {
			latest = data.Get()
			area.Repaint()
		})
		area.Draw(func(p *ui.Painter, r ui.Rect) {
			th := p.Theme()
			hairline := th.Resolve(k.hairline)
			dl := th.Resolve(k.download)
			ul := th.Resolve(k.upload)
			for _, tick := range latest.yt {
				p.Line(r.X, chart.Y(r, tick.At), r.X+r.W, chart.Y(r, tick.At), 1, hairline)
			}
			if len(latest.pts) < 2 {
				return
			}
			p.FillPath(chart.Area(r, latest.xs, nil, latest.rx, chart.CurveMonotone), dl.Alpha(0.14))
			p.StrokePath(chart.Line(r, latest.xs, latest.rx, chart.CurveMonotone), 2, dl)
			p.FillPath(chart.Area(r, latest.xs, nil, latest.tx, chart.CurveMonotone), ul.Alpha(0.10))
			p.StrokePath(chart.Line(r, latest.xs, latest.tx, chart.CurveMonotone), 2, ul)
		})
		chart.Select(area, chart.Selection{
			Index: sig.chartSel,
			Xs:    func() []float32 { return latest.xs },
			Label: L.ChartLabel(),
			Describe: func(i int) string {
				if i < 0 || i >= len(latest.pts) {
					return ""
				}
				return describeTrafficPt(latest.pts[i])
			},
		})
		ui.Dynamic(func() {
			d := data.Get()
			i := sig.chartSel.Get()
			if i < 0 || i >= len(d.pts) || d.pts[i].Gap {
				return
			}
			chart.RuleX(d.xs[i], 1).Style(style.Background(style.Palette.TextMuted.Alpha(0.6)))
			chart.Point(d.xs[i], d.rx[i], 9, 9).Style(style.Radius(4.5), style.Background(k.download), style.BorderWidth(2), style.BorderColor(style.Palette.Surface))
			chart.Point(d.xs[i], d.tx[i], 9, 9).Style(style.Radius(4.5), style.Background(k.upload), style.BorderWidth(2), style.BorderColor(style.Palette.Surface))
		})
	}).Label(L.ChartLabel()).Description(fmt.Sprintf("%s, %s", L.TrafficDownload(), L.TrafficUpload())).Style(style.Height(180), style.Width(style.Fill))
}
