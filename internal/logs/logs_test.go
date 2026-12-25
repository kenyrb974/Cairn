package logs

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestHide(t *testing.T) {
	page := func() []Line { // newest first
		return []Line{
			{Machine: "web1", Text: "-----END PRIVATE KEY-----"},
			{Machine: "web2", Text: "ok from 203.0.113.9"},
			{Machine: "web1", Text: "c2hvcnQ="},
			{Machine: "web1", Text: "-----BEGIN PRIVATE KEY-----"},
			{Machine: "web1", Text: "login pass\x1b[31mword=\x1b[0mhunter2, user alice@example.com from 203.0.113.9"},
		}
	}
	lines := page()
	hidden := hide(lines, false)
	if hidden != 7 || lines[2].Text != "[secret]" || lines[1].Text != "ok from [ip-1]" || lines[4].Text != "login password=[secret], user [email-1] from [ip-1]" {
		t.Errorf("%d %+v", hidden, lines)
	}
	lines = page()
	hide(lines, true)
	if lines[2].Text != "[secret]" || lines[4].Text != "login password=[secret], user alice@example.com from 203.0.113.9" {
		t.Errorf("personal data asked for: %+v", lines)
	}
	lines = []Line{{Text: strings.Repeat("é ", maxLine)}}
	if hide(lines, false); len([]rune(lines[0].Text)) != maxLine+1 {
		t.Error("long line not cut")
	}
}

func TestTerms(t *testing.T) {
	if got := Terms(`  timeout "out of memory" web1 timeout "" `); !slices.Equal(got, []string{"timeout", "out of memory", "web1"}) {
		t.Errorf("%q", got)
	}
	if got := Terms(`a b c d e f g h i j`); len(got) != maxTerms {
		t.Errorf("%d terms", len(got))
	}
}

// memorySource answers as Loki does: newest first, To excluded, cut at Limit.
type memorySource []Line

func (m memorySource) Places(context.Context, string, time.Time, time.Time) (Places, error) {
	return Places{}, nil
}
func (m memorySource) Search(_ context.Context, q Query) ([]Line, error) {
	var out []Line
	for _, l := range m {
		if !l.At.Before(q.From) && l.At.Before(q.To) && len(out) < q.Limit {
			out = append(out, l)
		}
	}
	return out, nil
}

// Every line shows once, also when many share the same moment.
func TestPages(t *testing.T) {
	start := time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)
	var src memorySource
	for i := range 3*PageSize + 50 {
		at := start.Add(-time.Duration(i) * time.Second)
		if i > 150 && i < 250 { // around the first cut
			at = start.Add(-150 * time.Second)
		} else if i >= 380 && i < 620 { // more than a page
			at = start.Add(-380 * time.Second)
		}
		src = append(src, Line{At: at, Text: fmt.Sprint(i)})
	}
	q := Query{From: start.Add(-time.Hour), To: start.Add(1)}
	var got []string
	skip := 0
	for page := 0; ; page++ {
		p, err := Run(t.Context(), src, q, skip, false)
		if err != nil || page > 10 {
			t.Fatal(page, err)
		}
		for _, l := range p.Lines {
			got = append(got, l.Text)
		}
		if !p.More {
			break
		}
		q.To, skip = p.Next, p.Skip
	}
	if len(got) != len(src) {
		t.Fatalf("%d lines, want %d", len(got), len(src))
	}
	for i, v := range got {
		if v != fmt.Sprint(i) {
			t.Fatalf("line %d is %s", i, v)
		}
	}
}
