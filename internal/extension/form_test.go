package extension

import (
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/sdk/protocol"
)

func TestFormsAreChecked(t *testing.T) {
	field := func(typ string) protocol.Field { return protocol.Field{Name: "a", Label: "A", Type: typ} }
	form := func(f ...protocol.Field) *protocol.Form { return &protocol.Form{Name: "f", Button: "Go", Fields: f} }
	view := func(forms ...*protocol.Form) *protocol.View {
		v := &protocol.View{}
		for _, f := range forms {
			v.Blocks = append(v.Blocks, protocol.Block{Type: "form", Form: f})
		}
		return v
	}
	if err := checkView(view(form(field("text")))); err != nil {
		t.Fatal(err)
	}
	many := form()
	for i := range maxFields + 1 {
		f := field("text")
		f.Name = "a" + strings.Repeat("b", i)
		many.Fields = append(many.Fields, f)
	}
	noButton, badName := form(field("text")), form(field("text"))
	noButton.Button, badName.Name = "", `f" onclick="x`
	odd := field("text")
	odd.Name = "csrf\""
	for name, v := range map[string]*protocol.View{
		"no form": view(nil), "same name twice": view(form(field("text")), form(field("text"))),
		"too many fields": view(many), "no button": view(noButton), "odd name": view(badName), "odd field": view(form(odd)),
		"password": view(form(field("password"))), "same field twice": view(form(field("text"), field("date"))),
		"list without choices": view(form(field("select"))),
	} {
		if err := checkView(v); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestBlocksAreChecked(t *testing.T) {
	chart := func(edit func(c *protocol.Chart)) protocol.Block {
		c := &protocol.Chart{Kind: "bars", Title: "T", Labels: []string{"a"}, Series: []protocol.ChartSeries{{Name: "s", Values: protocol.Values(1)}}}
		edit(c)
		return protocol.Block{Type: "chart", Chart: c}
	}
	table := func(o protocol.TableOptions, rows int) protocol.Block {
		b := protocol.Block{Type: "table", Columns: []string{"c"}, Table: &o}
		for range rows {
			b.Rows = append(b.Rows, []string{"x"})
		}
		return b
	}
	for name, b := range map[string]protocol.Block{
		"chart": chart(func(*protocol.Chart) {}), "gap": chart(func(c *protocol.Chart) { c.Series[0].Values[0] = nil }),
		"long table": table(protocol.TableOptions{Name: "t", PageSize: 20}, maxLongRows), "progress": {Type: "progress", Total: 1}, "job": {Type: "job", Job: "x"},
		"button": {Type: "form", Form: &protocol.Form{Name: "f", Button: "Go", Fields: []protocol.Field{{Name: "id", Type: protocol.FieldHidden, Value: "7"}}}},
	} {
		if err := checkView(&protocol.View{Blocks: []protocol.Block{b}}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, b := range map[string]protocol.Block{
		"no chart": {Type: "chart"}, "kind": chart(func(c *protocol.Chart) { c.Kind = "pie" }), "values": chart(func(c *protocol.Chart) { c.Labels = append(c.Labels, "b") }),
		"series": chart(func(c *protocol.Chart) { c.Series = nil }), "size": chart(func(c *protocol.Chart) { *c.Series[0].Values[0] = 1e300 }),
		"title": chart(func(c *protocol.Chart) { c.Title = "" }), "table name": table(protocol.TableOptions{Name: "a b"}, 1), "page size": table(protocol.TableOptions{Name: "t", PageSize: 1}, 1),
		"rows": table(protocol.TableOptions{Name: "t"}, maxRows+1), "paths": table(protocol.TableOptions{Name: "t", Paths: []string{"a"}}, 2),
		"outside": table(protocol.TableOptions{Name: "t", Paths: []string{"https://x"}}, 1), "tone": table(protocol.TableOptions{Name: "t", Tones: map[string]string{"x": "\"><b"}}, 1),
		"progress": {Type: "progress", Done: 2, Total: 1}, "job": {Type: "job"}, "tab": {Type: "tabs", Links: []protocol.Link{{Path: "/admin"}}},
	} {
		if err := checkView(&protocol.View{Blocks: []protocol.Block{b}}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// What a hidden field holds is what the page said, whatever is sent.
	f := &protocol.Form{Name: "f", Button: "Go", Fields: []protocol.Field{{Name: "id", Type: protocol.FieldHidden, Value: "7"}}}
	if values, _ := ReadForm(f, func(string) string { return "8" }); values["id"] != "7" {
		t.Errorf("%v", values)
	}
}

func TestReadForm(t *testing.T) {
	f := &protocol.Form{Name: "f", Button: "Go", Fields: []protocol.Field{
		{Name: "name", Label: "n", Type: "text", Required: true}, {Name: "size", Label: "s", Type: "number"},
		{Name: "agree", Label: "a", Type: "checkbox"}, {Name: "note", Label: "t", Type: "textarea"},
	}}
	sent := map[string]string{"name": " x ", "size": "1.5", "agree": "on", "note": "a\r\nb", "extra": "no"}
	values, problems := ReadForm(f, func(n string) string { return sent[n] })
	if len(problems) != 0 || len(values) != 4 || values["name"] != "x" || values["agree"] != "true" || values["note"] != "a\nb" {
		t.Errorf("%v %v", values, problems)
	}
	for field, bad := range map[string]string{"name": "  ", "size": "NaN", "note": strings.Repeat("é", maxText+1)} {
		_, problems := ReadForm(f, func(n string) string {
			if n == field {
				return bad
			}
			return sent[n]
		})
		if len(problems) != 1 || problems[field] == "" {
			t.Errorf("%s: %v", field, problems)
		}
	}
	for _, bad := range []string{"Inf", "1e999", "abc", "\xff"} {
		if checkInput(&f.Fields[1], bad) == "" {
			t.Errorf("%q is a number", bad)
		}
	}
}
