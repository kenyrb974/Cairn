package store

import (
	"strings"
	"testing"
)

func TestParseSteps(t *testing.T) {
	in := "Regarde les journaux /logs\n\n  Ouvre la page https://example.com/a  \nRedémarre\nNe pas suivre javascript:alert(1)\nNi //example.com/x\nNi http://example.com\nNi https://a:b@example.com\n/infra/serveurs\n"
	got, err := ParseSteps(in)
	want := []RunbookStep{{"Regarde les journaux", "/logs"}, {"Ouvre la page", "https://example.com/a"}, {"Redémarre", ""},
		{"Ne pas suivre javascript:alert(1)", ""}, {"Ni //example.com/x", ""}, {"Ni http://example.com", ""}, {"Ni https://a:b@example.com", ""}, {"/infra/serveurs", ""}}
	if err != nil || len(got) != len(want) {
		t.Fatalf("%v %+v", err, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("step %d: %+v, want %+v", i, got[i], want[i])
		}
	}
	again, err := ParseSteps(Runbook{Steps: got}.Text())
	if err != nil || len(again) != len(got) || again[1] != got[1] {
		t.Errorf("written and read again: %v %+v", err, again)
	}
	for _, bad := range []string{"", " \n ", strings.Repeat("a\n", 51), strings.Repeat("é", 501)} {
		if _, err := ParseSteps(bad); err == nil {
			t.Errorf("%.20q accepted", bad)
		}
	}
}
