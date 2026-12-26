package webkit

import (
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/sdk/protocol"
)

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
	for field, bad := range map[string]string{"name": "  ", "size": "NaN", "note": strings.Repeat("é", MaxText+1)} {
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
