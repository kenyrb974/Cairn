package web

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Blocks of the extensions that Cairn works on by itself: tables one can
// sort, search and leaf through, and the state of a long work.

// tablePrefix marks what the address says of the tables. The extension does
// not receive it.
const tablePrefix = "t."

type extTable struct {
	Columns []extColumn
	Rows    []extRow
	// Search: the form keeps the rest of the address.
	Search  bool
	Name    string // of the input
	Typed   string
	Keep    []keptValue
	Pager   *pager
	Nothing bool // the search finds nothing
}

type extColumn struct{ Label, URL, Dir string } // Dir: ascending, descending or ""

type extRow struct {
	Cells []extCell
	Path  string
	index int
}

type extCell struct{ Text, Tone string }

type keptValue struct{ Name, Value string }

func arrangeTable(b protocol.Block, at url.Values) extTable {
	o := b.Table
	if o == nil {
		o = &protocol.TableOptions{}
	}
	var t extTable
	for i, r := range b.Rows {
		row := extRow{index: i}
		for _, text := range r {
			row.Cells = append(row.Cells, extCell{text, o.Tones[text]})
		}
		if len(o.Paths) > 0 {
			row.Path = o.Paths[i]
		}
		t.Rows = append(t.Rows, row)
	}
	key := func(what string) string { return tablePrefix + o.Name + "." + what }
	with := func(set ...string) string { // the same page, with other values
		q := url.Values{}
		for k, v := range at {
			q[k] = v
		}
		for i := 0; i < len(set); i += 2 {
			q.Del(set[i])
			if set[i+1] != "" {
				q.Set(set[i], set[i+1])
			}
		}
		return "?" + q.Encode()
	}
	if o.Search {
		t.Search, t.Name, t.Typed = true, key("q"), strings.TrimSpace(truncateRunes(at.Get(key("q")), 100))
		for k, v := range at {
			if k != key("q") && k != key("p") && len(v) > 0 {
				t.Keep = append(t.Keep, keptValue{k, v[0]})
			}
		}
		slices.SortFunc(t.Keep, func(a, b keptValue) int { return strings.Compare(a.Name, b.Name) })
		if t.Typed != "" {
			words := strings.Fields(foldText(t.Typed))
			t.Rows = slices.DeleteFunc(t.Rows, func(r extRow) bool {
				var all strings.Builder
				for _, c := range r.Cells {
					all.WriteString(foldText(c.Text) + "\n")
				}
				return slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(all.String(), w) })
			})
			t.Nothing = len(t.Rows) == 0
		}
	}
	by, _ := strconv.Atoi(at.Get(key("s"))) // 2: the second column; -2: the other way
	if !o.Sort || by > len(b.Columns) || -by > len(b.Columns) {
		by = 0
	}
	if by != 0 {
		col := max(by, -by) - 1
		slices.SortStableFunc(t.Rows, func(x, y extRow) int {
			n := compareCells(x.Cells[col].Text, y.Cells[col].Text)
			if by < 0 {
				n = -n
			}
			return n
		})
	}
	for i, label := range b.Columns {
		c := extColumn{Label: label}
		if o.Sort {
			next := i + 1
			switch by {
			case i + 1:
				c.Dir, next = "ascending", -next
			case -(i + 1):
				c.Dir = "descending"
			}
			c.URL = with(key("s"), strconv.Itoa(next), key("p"), "")
		}
		t.Columns = append(t.Columns, c)
	}
	if o.PageSize > 0 {
		n := len(t.Rows)
		p := pager{Total: n, Pages: max(1, (n+o.PageSize-1)/o.PageSize)}
		p.Page, _ = strconv.Atoi(at.Get(key("p")))
		p.Page = min(max(p.Page, 1), p.Pages)
		from := (p.Page - 1) * o.PageSize
		to := min(from+o.PageSize, n)
		p.From, p.To = min(from+1, n), to
		if p.Page > 1 {
			p.Prev = with(key("p"), strconv.Itoa(p.Page-1))
		}
		if p.Page < p.Pages {
			p.Next = with(key("p"), strconv.Itoa(p.Page+1))
		}
		t.Rows, t.Pager = t.Rows[from:to], &p
	}
	return t
}

// compareCells puts numbers in the order of numbers ("9 %" before "12 %"),
// before the texts.
func compareCells(a, b string) int {
	x, aNum := cellNumber(a)
	y, bNum := cellNumber(b)
	switch {
	case aNum && bNum:
		return cmp.Compare(x, y)
	case aNum:
		return -1
	case bNum:
		return 1
	}
	return strings.Compare(foldText(a), foldText(b))
}

var accents = strings.NewReplacer("à", "a", "â", "a", "ä", "a", "ç", "c", "é", "e", "è", "e", "ê", "e", "ë", "e", "î", "i", "ï", "i", "ô", "o", "ö", "o", "ù", "u", "û", "u", "ü", "u")

// foldText ignores the case and the accents.
func foldText(s string) string { return accents.Replace(strings.ToLower(s)) }

// cellNumber reads a figure followed by nothing or by a unit. A date or an
// address is not a number.
func cellNumber(s string) (float64, bool) {
	s = strings.NewReplacer(" ", "", "\u00a0", "", "\u202f", "", ",", ".").Replace(s)
	i := strings.LastIndexAny(s, "0123456789") + 1
	if i == 0 || len(s)-i > 6 {
		return 0, false
	}
	n, err := strconv.ParseFloat(s[:i], 64)
	return n, err == nil
}

// ownQuery is what the extension receives of the address.
func ownQuery(q url.Values) url.Values {
	out := url.Values{}
	for k, v := range q {
		if !strings.HasPrefix(k, tablePrefix) {
			out[k] = v
		}
	}
	return out
}

// tabOpen says whether a tab leads to the page that is open.
func tabOpen(d extensionScreenData, path string) bool {
	path, _, _ = strings.Cut(path, "?")
	return strings.Trim(path, "/") == d.Path
}

func (s *Server) jobReader(ctx context.Context) func(string) (store.Job, error) {
	return func(id string) (store.Job, error) { return s.Jobs.Store.JobByID(ctx, id) }
}

// extJobs reads the long works a page shows, among those of the extension.
func (s *Server) extJobs(d *extensionScreenData, read func(id string) (store.Job, error), v *viewer, lang string) {
	if s.Jobs == nil {
		return
	}
	for _, b := range d.View.Blocks {
		if b.Type != "job" {
			continue
		}
		j, err := read(b.Job)
		if err != nil || j.Extension != d.ID {
			continue
		}
		if row, ok := s.jobRow(j, v, lang); ok {
			if d.Jobs == nil {
				d.Jobs = map[string]*jobRow{}
			}
			d.Jobs[b.Job] = &row
			d.Moving = d.Moving || row.Open()
		}
	}
	// A page that comes back by itself would erase what is being typed.
	d.Typing = slices.ContainsFunc(d.View.Blocks, func(b protocol.Block) bool { return b.Type == "form" || b.Table != nil && b.Table.Search })
}
