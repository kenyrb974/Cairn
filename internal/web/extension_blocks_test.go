package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/sdk/protocol"
)

func TestArrangeTable(t *testing.T) {
	b := protocol.Block{Type: "table", Columns: []string{"Name", "Load"}, Rows: [][]string{
		{"Zoé", "12 %"}, {"alice", "9 %"}, {"Émile", "—"}, {"bob", "1 200 %"}, {"chloe", "9 %"}, {"dan", "2026-01-02"}},
		Table: &protocol.TableOptions{Name: "t", Sort: true, Search: true, PageSize: 5, Tones: map[string]string{"—": "warn"}, Paths: []string{"z", "a", "e", "b", "c", "d"}}}
	names := func(q string) string {
		at, _ := url.ParseQuery(q)
		tb := arrangeTable(b, at)
		var out []string
		for _, r := range tb.Rows {
			if r.Path[0] != foldText(r.Cells[0].Text)[0] {
				t.Errorf("%s: %q leads to %q", q, r.Cells[0].Text, r.Path)
			}
			out = append(out, r.Cells[0].Text)
		}
		return strings.Join(out, " ")
	}
	for q, want := range map[string]string{
		"":                 "Zoé alice Émile bob chloe",
		"t.t.p=2":          "dan",
		"t.t.p=99":         "dan",
		"t.t.p=-1":         "Zoé alice Émile bob chloe",
		"t.t.s=1":          "alice bob chloe dan Émile",
		"t.t.s=-1":         "Zoé Émile dan chloe bob",
		"t.t.s=2":          "alice chloe Zoé bob dan",
		"t.t.s=7":          "Zoé alice Émile bob chloe",
		"t.t.q=emile":      "Émile",
		"t.t.q=o+9":        "chloe",
		"t.t.q=nobody":     "",
		"t.other.q=nobody": "Zoé alice Émile bob chloe",
	} {
		if got := names(q); got != want {
			t.Errorf("%q: %q, want %q", q, got, want)
		}
	}
	at, _ := url.ParseQuery("x=1&t.t.q=9&t.t.p=1&t.t.s=1")
	tb := arrangeTable(b, at)
	if u := tb.Columns[0].URL; u != "?t.t.q=9&t.t.s=-1&x=1" || tb.Columns[0].Dir != "ascending" {
		t.Errorf("%+v", tb.Columns[0])
	}
	if len(tb.Keep) != 2 {
		t.Errorf("%+v", tb.Keep)
	}
	if own := ownQuery(at); len(own) != 1 {
		t.Errorf("the extension receives %v", own)
	}
	b.Table = nil
	if tb := arrangeTable(b, at); len(tb.Rows) != 6 || tb.Pager != nil || tb.Columns[0].URL != "" {
		t.Errorf("a plain table: %+v", tb)
	}
}

// checkExampleBlocks: tabs, a table Cairn sorts, a chart, a confirmation.
func checkExampleBlocks(t *testing.T, b *browser) {
	const page = "/extensions/" + exampleID
	_, body := b.get(page + "/servers?t.servers.s=1")
	for _, want := range []string{"survie-alice", `aria-sort="ascending"`, `<svg class="chart`, "Voir les chiffres", `aria-current="page">Serveurs</a>`, `badge badge-warn">suspendu`} {
		if !strings.Contains(body, want) {
			t.Errorf("servers page without %q", want)
		}
	}
	if _, body := b.get(page + "/servers?t.servers.q=ALICE"); !strings.Contains(body, "survie-alice") || strings.Contains(body, "bob-modded") {
		t.Error("the search does not filter")
	}
	if _, body := b.get(page + "/servers?t.servers.q=%3Cscript%3E"); !strings.Contains(body, "Rien ne correspond") || strings.Contains(body, "<script>") {
		t.Error("an empty search")
	}
	notes := page + "/notes"
	b.post(notes, notes, url.Values{"formulaire": {"add"}, "champ.about": {"other"}, "champ.text": {"to confirm"}})
	if res, body := b.post(notes, notes, url.Values{"formulaire": {"clear"}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Coche cette case") {
		t.Errorf("sent without the confirmation: %d", res.StatusCode)
	}
	if _, body := b.get(notes); !strings.Contains(body, "to confirm") {
		t.Error("erased without the confirmation")
	}
}
