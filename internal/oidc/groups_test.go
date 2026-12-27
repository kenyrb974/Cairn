package oidc

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestGroupsOf(t *testing.T) {
	const token = `{"sub":"s","groups":["a","b",3],"one":"x","realm_access":{"roles":["r"]},"https://example.com/g":["u"],"n":4}`
	var c allClaims
	if err := json.Unmarshal([]byte(token), &c); err != nil || c.Subject != "s" {
		t.Fatalf("%+v, %v", c, err)
	}
	for claim, want := range map[string][]string{"": nil, "groups": {"a", "b"}, "one": {"x"}, "realm_access.roles": {"r"}, "https://example.com/g": {"u"}} {
		if got, told := groupsOf(c.all, claim); !told || !slices.Equal(got, want) {
			t.Errorf("%q: %v, %t", claim, got, told)
		}
	}
	for _, claim := range []string{"n", "missing", "realm_access.missing", "one.x"} {
		if got, told := groupsOf(c.all, claim); told || got != nil {
			t.Errorf("%q: %v", claim, got)
		}
	}
}
