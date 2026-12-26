package store

import (
	"slices"
	"testing"
)

func TestRolePermissions(t *testing.T) {
	all := []string{PermIssues, PermCustomers, PermFinance, PermInfra, PermNetwork, PermStatus, PermAudit, PermSources, PermUsers, PermTokens, PermAssistant, PermLogs, PermRunbooks}
	// r: reads, w: reads and acts; anything not listed must be refused.
	want := map[string]map[string]string{
		RoleCEO: {PermIssues: "r", PermCustomers: "w", PermFinance: "w", PermInfra: "r", PermNetwork: "r", PermStatus: "w",
			PermAudit: "r", PermSources: "r", PermUsers: "r", PermAssistant: "w", PermRunbooks: "w"},
		RoleAccountant: {PermCustomers: "r", PermFinance: "w"},
		RoleStaff:      {PermIssues: "r", PermCustomers: "w", PermInfra: "r", PermNetwork: "r", PermStatus: "w", PermAssistant: "w", PermRunbooks: "w"},
		RoleTech:       {PermIssues: "r", PermInfra: "w", PermNetwork: "w", PermStatus: "w", PermSources: "r", PermAssistant: "w", PermRunbooks: "w", PermLogs: "r"},
		RoleBilling:    {PermIssues: "r", PermCustomers: "w", PermFinance: "w", PermRunbooks: "r"},
		RoleInfra:      {PermIssues: "r", PermInfra: "w", PermStatus: "w", PermRunbooks: "w"},
		RoleNetwork:    {PermIssues: "r", PermNetwork: "w", PermRunbooks: "r"},
	}
	for _, role := range Roles {
		u := User{Roles: []string{role}}
		for _, p := range all {
			lvl := want[role][p]
			if role == RoleAdmin {
				lvl = "w"
			}
			if got := u.Can(p); got != (lvl != "") {
				t.Errorf("%s reads %s: %v", role, p, got)
			}
			if got := u.Can(Write(p)); got != (lvl == "w") {
				t.Errorf("%s acts on %s: %v", role, p, got)
			}
		}
		if u.Can("") || role != RoleAdmin && (u.Can("unknown") || u.Can(RoleAdmin) || u.Can(Write(RoleAdmin))) {
			t.Errorf("%s: holds a permission nobody gave", role)
		}
	}
	// "billing" covers customers and finance: half of it is not enough.
	for role, ok := range map[string]bool{RoleBilling: true, RoleCEO: true, RoleAccountant: true, RoleStaff: false, RoleTech: false} {
		if RoleCan(role, "billing") != ok {
			t.Errorf("%s reads billing: %v", role, !ok)
		}
	}
	if RoleCan(RoleAccountant, "billing:write") {
		t.Error("the accountant may suspend services")
	}
	two := User{Roles: []string{RoleAccountant, RoleTech}}
	if !two.Can(PermFinance) || !two.Can(Write(PermInfra)) || two.Can(Write(PermCustomers)) {
		t.Error("two roles must give the sum of their rights, no more")
	}
	if (User{Roles: []string{"from-the-future"}}).Can(PermIssues) {
		t.Error("an unknown role opens something")
	}
}

func TestScopes(t *testing.T) {
	for _, c := range []struct {
		scope   string
		yes, no []string
	}{
		{ScopeBilling, []string{PermCustomers, PermFinance, PermIssues, ScopeBilling}, []string{Write(PermCustomers), Write(PermFinance), PermInfra}},
		{ScopeBillingWrite, []string{Write(PermCustomers), Write(PermFinance), PermFinance}, []string{PermInfra, PermAudit}},
		{ScopeInfra, []string{PermInfra, PermStatus, PermIssues}, []string{ScopeInfraWrite, PermCustomers}},
		{ScopeNetwork, []string{PermNetwork, PermIssues}, []string{PermInfra}},
		{ScopeAudit, []string{PermAudit, PermIssues}, []string{PermUsers}},
		{PermFinance, []string{PermFinance}, []string{Write(PermFinance), PermCustomers, PermIssues, ScopeBilling}},
		{Write(PermCustomers), []string{PermCustomers, Write(PermCustomers)}, []string{PermFinance, ScopeBillingWrite}},
	} {
		tok := APIToken{Scopes: []string{c.scope}}
		for _, p := range c.yes {
			if !tok.Has(p) {
				t.Errorf("scope %s should give %s", c.scope, p)
			}
		}
		for _, p := range c.no {
			if tok.Has(p) {
				t.Errorf("scope %s gives %s", c.scope, p)
			}
		}
	}
}

func TestCheckRoles(t *testing.T) {
	if got, err := CheckRoles([]string{"ceo", "tech", "ceo"}); err != nil || !slices.Equal(got, []string{"ceo", "tech"}) {
		t.Errorf("%v %v", got, err)
	}
	for _, bad := range [][]string{nil, {"boss"}, {"ceo", ""}} {
		if _, err := CheckRoles(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
