package webkit

import (
	"bytes"
	"fmt"
	"html/template"
	"math"
	"strconv"
	"strings"

	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Charts described by an extension, checked by package extension. Drawn on
// the server as SVG, the same in the console and in the customer portal.

const (
	chartW, chartH    = 960, 240
	chartLeft         = 72
	chartTop          = 12
	chartPlot         = chartH - chartTop - 32
	chartMaxAxisTexts = 12
)

var chartTmpl = template.Must(template.New("chart").Parse(`<ul class="legend">{{range .Legend}}<li><span class="swatch swatch-s{{.N}}"></span>{{.Name}}</li>{{end}}</ul>
<div class="chart-scroll"><svg class="chart chart-wide" viewBox="0 0 {{.W}} {{.H}}" role="img" aria-label="{{.Title}}">
{{range .Ticks}}<line class="grid-line" x1="{{$.Left}}" x2="{{$.W}}" y1="{{.Y}}" y2="{{.Y}}"/><text class="axis" x="{{$.Left}}" dx="-8" y="{{.Y}}" dy="4" text-anchor="end">{{.Text}}</text>{{end}}
{{range .Bars}}<rect class="s{{.N}}" x="{{.X}}" y="{{.Y}}" width="{{.W}}" height="{{.H}}" rx="1"/>{{end}}
{{range .Lines}}<polyline class="line l{{.N}}" points="{{.Points}}"/>{{end}}
{{range .Dots}}<circle class="s{{.N}}" cx="{{.X}}" cy="{{.Y}}" r="2.5"/>{{end}}
{{range .Marks}}<text class="axis" x="{{.X}}" y="{{$.LabelY}}" text-anchor="middle">{{.Text}}</text>{{end}}
{{range .Slots}}<g class="slot"><title>{{.Text}}</title><rect class="hit" x="{{.X}}" y="{{$.Top}}" width="{{.W}}" height="{{$.Plot}}"/></g>{{end}}
<line class="zero-line" x1="{{$.Left}}" x2="{{$.W}}" y1="{{.Zero}}" y2="{{.Zero}}"/>
</svg></div>`))

type chartMark struct {
	X, Y, W, H, N int
	Text, Points  string
	Name          string
}

type chartView struct {
	W, H, Left, Top, Plot, LabelY, Zero            int
	Title                                          string
	Legend, Ticks, Bars, Lines, Dots, Marks, Slots []chartMark
}

// Chart draws c. Everything it holds is escaped.
func Chart(c *protocol.Chart) template.HTML {
	d := chartView{W: chartW, H: chartH, Left: chartLeft, Top: chartTop, Plot: chartPlot, LabelY: chartH - 10, Title: c.Title}
	lo, hi, whole := 0.0, 0.0, true
	for _, s := range c.Series {
		for _, v := range s.Values {
			if v != nil {
				lo, hi, whole = min(lo, *v), max(hi, *v), whole && *v == math.Trunc(*v)
			}
		}
	}
	if lo == hi {
		hi = 1
	}
	step := chartStep(hi - lo)
	if whole {
		step = max(step, 1) // no half server
	}
	bottom, top := math.Floor(lo/step), math.Ceil(hi/step) // in steps, to stay exact
	y := func(v float64) int {
		return chartTop + int(math.Round((top-v/step)/(top-bottom)*chartPlot))
	}
	for i := bottom; i <= top; i++ {
		d.Ticks = append(d.Ticks, chartMark{Y: y(i * step), Text: chartNumber(i*step) + unit(c.Unit)})
	}
	d.Zero = y(0)
	n := len(c.Labels)
	slot := float64(chartW-chartLeft) / float64(n)
	every := (n + chartMaxAxisTexts - 1) / chartMaxAxisTexts
	for i, l := range c.Labels {
		x := chartLeft + float64(i)*slot
		text := l
		for k, s := range c.Series {
			if v := s.Values[i]; v != nil {
				text += " · " + s.Name + " " + chartNumber(*v) + unit(c.Unit)
				if c.Kind == protocol.ChartBars {
					w := min(28, slot*0.7/float64(len(c.Series)))
					a, b := y(max(*v, 0)), y(min(*v, 0))
					d.Bars = append(d.Bars, chartMark{N: k + 1, X: int(x + slot/2 + (float64(k)-float64(len(c.Series))/2)*w), Y: a, W: max(int(w)-1, 1), H: b - a})
				}
			}
		}
		d.Slots = append(d.Slots, chartMark{X: int(x), W: max(int(slot), 1), Text: text})
		if i%every == 0 {
			d.Marks = append(d.Marks, chartMark{X: int(x + slot/2), Text: l})
		}
	}
	for k, s := range c.Series {
		d.Legend = append(d.Legend, chartMark{N: k + 1, Name: s.Name})
		if c.Kind != protocol.ChartLines {
			continue
		}
		var run []string
		for i := 0; i <= n; i++ {
			if i < n && s.Values[i] != nil {
				run = append(run, fmt.Sprintf("%d,%d", int(chartLeft+(float64(i)+0.5)*slot), y(*s.Values[i])))
				continue
			}
			if len(run) == 1 { // a measure alone between two gaps
				var x, y int
				fmt.Sscanf(run[0], "%d,%d", &x, &y)
				d.Dots = append(d.Dots, chartMark{N: k + 1, X: x, Y: y})
			} else if len(run) > 1 {
				d.Lines = append(d.Lines, chartMark{N: k + 1, Points: strings.Join(run, " ")})
			}
			run = nil
		}
	}
	var b bytes.Buffer
	if err := chartTmpl.Execute(&b, d); err != nil {
		return ""
	}
	return template.HTML(b.String())
}

// ChartRows are the figures of a chart, one row for each label.
func ChartRows(c *protocol.Chart) [][]string {
	out := make([][]string, len(c.Labels))
	for i, l := range c.Labels {
		out[i] = []string{l}
		for _, s := range c.Series {
			cell := "—"
			if v := s.Values[i]; v != nil {
				cell = chartNumber(*v) + unit(c.Unit)
			}
			out[i] = append(out[i], cell)
		}
	}
	return out
}

func unit(u string) string {
	if u == "" {
		return ""
	}
	return " " + u
}

// chartStep is 1, 2 or 5 times a power of ten, for about four lines.
func chartStep(span float64) float64 {
	mag := math.Pow(10, math.Floor(math.Log10(span/4)))
	for _, m := range []float64{1, 2, 5} {
		if m*mag >= span/4 {
			return m * mag
		}
	}
	return 10 * mag
}

// chartNumber has three decimals at most, and groups of three digits.
func chartNumber(v float64) string {
	text := strconv.FormatFloat(math.Round(v*1000)/1000, 'f', -1, 64)
	if text == "-0" {
		return "0"
	}
	whole, rest, found := strings.Cut(strings.TrimPrefix(text, "-"), ".")
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "\u202f" + whole[i:]
	}
	if found {
		whole += "." + rest
	}
	if strings.HasPrefix(text, "-") {
		whole = "-" + whole
	}
	return whole
}
