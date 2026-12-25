// Package logs searches the logs of the machines where they already are.
// Cairn keeps no copy: a source implements Searcher and is asked on each
// search. How long the logs are kept is that source's setting.
package logs

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/mask"
)

const (
	PageSize  = 200                 // lines shown at once
	MaxPeriod = 30 * 24 * time.Hour // Loki refuses longer queries by default
	MaxText   = 200                 // of what is searched, in bytes
	maxTerms  = 8
	maxLine   = 4000 // characters shown of one line
)

var (
	// ErrRefused: the source understood the question and refused it, often
	// because the period holds too much.
	ErrRefused = errors.New("the log source refused this search")
	// ErrNoLabels: the source holds nothing for the period.
	ErrNoLabels = errors.New("no log on this period")
)

// Query is one search. Lines come newest first.
type Query struct {
	Machine, Service string
	Terms            []string // each must be in the line, whatever the case
	Level            Level
	From, To         time.Time // To is excluded
	Limit            int
}

type Level string

const (
	Any      Level = ""
	Warnings Level = "warn" // and errors
	Errors   Level = "error"
)

// LevelWords are looked for in the text of the lines: not every program
// gives a level, and not every source stores it.
func LevelWords(l Level) []string {
	words := []string{"error", "erreur", "fatal", "critical", "crit", "severe", "panic", "exception", "fail", "failed", "failure", "emerg", "alert"}
	switch l {
	case Errors:
		return words
	case Warnings:
		return append(words, "warn", "warning", "avertissement")
	}
	return nil
}

type Line struct {
	At      time.Time
	Machine string
	Service string
	Text    string
}

// Places are the machines and services that sent logs over a period.
type Places struct {
	Machines, Services []string
}

// Searcher is implemented by the sources that hold logs.
type Searcher interface {
	// Places lists the services of one machine, or all when it is empty.
	Places(ctx context.Context, machine string, from, to time.Time) (Places, error)
	Search(ctx context.Context, q Query) ([]Line, error)
}

// Terms splits what was typed in words; quotes keep a phrase together.
func Terms(s string) []string {
	var out []string
	for i, part := range strings.Split(s, `"`) {
		words := []string{part}
		if i%2 == 0 {
			words = strings.Fields(part)
		}
		for _, w := range words {
			if w = strings.TrimSpace(w); w != "" && !slices.Contains(out, w) && len(out) < maxTerms {
				out = append(out, w)
			}
		}
	}
	return out
}

// Page is what one search shows.
type Page struct {
	Lines  []Line
	Hidden int       // secrets and personal data masked
	More   bool      // older lines exist
	Next   time.Time // To of the next page
	Skip   int       // its lines already shown
}

// Run searches one page. skip is how many of the first lines, all of the
// last moment before q.To, the page before has already shown. personal
// shows addresses, e-mails and names; secrets are always masked.
func Run(ctx context.Context, s Searcher, q Query, skip int, personal bool) (Page, error) {
	skip = min(max(skip, 0), 4*PageSize)
	q.Limit = PageSize + skip + 1
	lines, err := s.Search(ctx, q)
	if err != nil {
		return Page{}, err
	}
	last := q.To.Add(-1)
	n := 0
	for n < skip && n < len(lines) && lines[n].At.Equal(last) {
		n++
	}
	lines = lines[n:]
	p := Page{Lines: lines}
	if len(lines) > PageSize {
		p.Lines, p.More = lines[:PageSize], true
		at := p.Lines[PageSize-1].At
		p.Next = at.Add(1)
		for i := PageSize - 1; i >= 0 && p.Lines[i].At.Equal(at); i-- {
			p.Skip++
		}
		if at.Equal(last) { // the whole page is of one moment
			p.Skip += n
		}
	}
	p.Hidden = hide(p.Lines, personal)
	return p, nil
}

// hide masks the lines, newest first, and cuts the longest ones. One mask
// serves the whole page: the same address keeps the same mark everywhere.
func hide(lines []Line, personal bool) (hidden int) {
	var all []string
	for _, l := range lines {
		all = append(all, mask.Clean(l.Text))
	}
	m := mask.New(mask.Learn(strings.Join(all, "\n")))
	inKey := map[string]bool{} // a private key goes on over several lines
	for i := len(lines) - 1; i >= 0; i-- {
		l := &lines[i]
		from := l.Machine + "\x00" + l.Service
		begins, ends := keyBegin.MatchString(all[i]), keyEnd.MatchString(all[i])
		text := all[i]
		switch {
		case inKey[from]:
			text = "[secret]"
			hidden++
		case personal:
			var n int
			text, n = mask.Secrets(text)
			hidden += n
		default:
			text = m.Text(text)
		}
		inKey[from] = (inKey[from] || begins) && !ends
		text = strings.Trim(text, "\n")
		if r := []rune(text); len(r) > maxLine {
			text = string(r[:maxLine]) + "…"
		}
		l.Text = text
	}
	for _, c := range m.Counts() {
		hidden += c.N
	}
	return hidden
}

var (
	keyBegin = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY`)
	keyEnd   = regexp.MustCompile(`-----END [A-Z0-9 ]*PRIVATE KEY`)
)
