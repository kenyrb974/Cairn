package webkit

import (
	"encoding/xml"
	"io"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/sdk/protocol"
)

func TestChart(t *testing.T) {
	two := protocol.Values(1, -2.5, 3)
	two[1] = nil
	for name, c := range map[string]*protocol.Chart{
		"bars":    {Kind: "bars", Title: "T", Labels: []string{"a", "b", "c"}, Series: []protocol.ChartSeries{{Name: "x", Values: protocol.Values(1, -2.5, 3)}, {Name: "y", Values: two}}},
		"gaps":    {Kind: "lines", Title: "T", Labels: []string{"a", "b", "c"}, Series: []protocol.ChartSeries{{Name: "x", Values: two}}},
		"zeros":   {Kind: "bars", Title: "T", Labels: []string{"a"}, Series: []protocol.ChartSeries{{Name: "x", Values: protocol.Values(0)}}},
		"nothing": {Kind: "lines", Title: "T", Labels: []string{"a"}, Series: []protocol.ChartSeries{{Name: "x", Values: []*float64{nil}}}},
		"huge":    {Kind: "bars", Title: "T", Labels: []string{"a", "b"}, Series: []protocol.ChartSeries{{Name: "x", Values: protocol.Values(1e15, -1e15)}}},
		"tiny":    {Kind: "lines", Title: "T", Labels: []string{"a", "b"}, Series: []protocol.ChartSeries{{Name: "x", Values: protocol.Values(1e-9, 5e-324)}}},
		"hostile": {Kind: "bars", Title: `"><script>`, Unit: "<b>", Labels: []string{"</svg>"}, Series: []protocol.ChartSeries{{Name: "<i>", Values: protocol.Values(1)}}},
	} {
		out := string(Chart(c))
		if out == "" || strings.Contains(out, "NaN") || strings.Contains(out, "<script") || strings.Contains(out, "<b>") || strings.Contains(out, "<i>") {
			t.Errorf("%s: %s", name, out)
		}
		if n := strings.Count(out, "<line "); n > 20 {
			t.Errorf("%s: %d lines", name, n)
		}
		d := xml.NewDecoder(strings.NewReader("<x>" + out + "</x>"))
		for {
			if _, err := d.Token(); err == io.EOF {
				break
			} else if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		if rows := ChartRows(c); len(rows) != len(c.Labels) || len(rows[0]) != len(c.Series)+1 {
			t.Errorf("%s: %v", name, rows)
		}
	}
	for v, want := range map[float64]string{1234567.5: "1\u202f234\u202f567.5", -1000: "-1\u202f000", 0.1 + 0.2: "0.3", -0.00001: "0", 999: "999"} {
		if got := chartNumber(v); got != want {
			t.Errorf("%v: %q", v, got)
		}
	}
}
