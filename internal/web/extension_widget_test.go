package web

import (
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// A block of an extension on the page of a server or a customer shows every
// kind of block: a table there once answered 500 for the whole page.
func TestWidgetShowsEveryBlock(t *testing.T) {
	s := &Server{Store: memory.New(), Version: "test"}
	handler(t, s)
	page, err := s.pages["fr/server"]()
	if err != nil {
		t.Fatal(err)
	}
	view := &protocol.View{Title: "Filtre", Blocks: []protocol.Block{
		{Type: "section", Text: "Ports"},
		{Type: "tabs", Links: []protocol.Link{{Label: "Vue", Path: "vue"}}},
		{Type: "table", Columns: []string{"Port"}, Rows: [][]string{{"25565"}}, Table: &protocol.TableOptions{Name: "ports", Search: true, Sort: true}},
		{Type: "form", Form: &protocol.Form{Name: "add", Button: "Ajouter"}},
	}}
	var b strings.Builder
	if err := page.ExecuteTemplate(&b, "extWidgets", []extensionWidget{{extensionScreenData: extensionScreenData{ID: exampleID, View: view}, Page: true}}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"25565", "Ports", "Vue", `href="/extensions/` + exampleID + `">Ouvrir`} {
		if !strings.Contains(out, want) {
			t.Errorf("without %q: %s", want, out)
		}
	}
	// The search, the sort and a new card belong to the page of the extension.
	if strings.Count(out, "<section") != 1 || strings.Contains(out, `class="filters"`) {
		t.Errorf("drawn as a page: %s", out)
	}
}
