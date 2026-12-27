package store

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Permissions are what the console and the API check. "x" reads an area,
// "x:write" acts on it (and reads it). Roles and API scopes are only
// bundles of permissions: pages never check a role by name.
const (
	PermIssues    = "issues"    // drift findings, all areas together
	PermCustomers = "customers" // customers and services; write: suspend, unsuspend
	PermTickets   = "tickets"   // support tickets and their messages; write: tie one to a customer
	PermFinance   = "finance"   // profitability, ledger, payments, machine costs; write: entries, import
	PermInfra     = "infra"     // servers, nodes, VMs, backups; write: refresh, direct panel action
	PermNetwork   = "network"   // DNS, tunnels; write: linking accounts
	PermStatus    = "status"    // status page and notices; write: publish
	PermSLA       = "sla"       // promised availability and its reports; write: commitments, exclusions
	PermAudit     = "audit"     // audit log
	PermSources   = "sources"   // state of the connected systems
	PermUsers     = "users"     // console accounts; write: create, change roles, disable
	PermTokens    = "tokens"    // API tokens and their documentation
	PermSettings  = "settings"  // configuration: sources, tasks, alerts, finance; administrators only
	// Installed extensions; write: install, approve, configure, remove.
	PermExtensions = "extensions"
	// Automations; write: create, change, remove. A rule also asks for the
	// right to read what it watches.
	PermAutomations = "automations"
	// AI assistant; write: ask for an explanation (it costs money and sends text out).
	PermAssistant = "assistant"
	// Runbooks of the team; write: create, change, follow one.
	PermRunbooks = "runbooks"
	// Search in the logs of the machines: they hold personal data, so this
	// is apart from infra. Reading is all there is.
	PermLogs = "logs"
)

const writeSuffix = ":write"

// Write names the permission to act on an area.
func Write(perm string) string {
	if strings.HasSuffix(perm, writeSuffix) {
		return perm
	}
	return perm + writeSuffix
}

// Roles of an account. An account may hold several: it gets the sum.
const (
	RoleCEO        = "ceo"        // sees everything but API tokens, acts on the business side
	RoleAccountant = "accountant" // money only
	RoleStaff      = "staff"      // customer support
	RoleTech       = "tech"       // servers, network, status page
	RoleAdmin      = "admin"      // everything, accounts and API tokens included

	// One role per area, from before the job roles. Existing accounts
	// keep them, with the same rights.
	RoleBilling = "billing"
	RoleInfra   = "infra"
	RoleNetwork = "network"
)

// JobRoles are offered first when creating an account.
var JobRoles = []string{RoleCEO, RoleAccountant, RoleStaff, RoleTech, RoleAdmin}

// AreaRoles open one area each.
var AreaRoles = []string{RoleBilling, RoleInfra, RoleNetwork}

var Roles = slices.Concat(JobRoles, AreaRoles)

// rolePerms is the whole access table. Admin is absent: it holds every
// permission, those added later included.
var rolePerms = map[string][]string{
	RoleCEO: {PermIssues, PermCustomers + writeSuffix, PermTickets + writeSuffix, PermFinance + writeSuffix, PermInfra, PermNetwork,
		PermStatus + writeSuffix, PermSLA + writeSuffix, PermAudit, PermSources, PermUsers, PermExtensions, PermAutomations + writeSuffix, PermAssistant + writeSuffix, PermRunbooks + writeSuffix},
	RoleAccountant: {PermCustomers, PermFinance + writeSuffix},
	RoleStaff:      {PermIssues, PermCustomers + writeSuffix, PermTickets + writeSuffix, PermInfra, PermNetwork, PermStatus + writeSuffix, PermSLA, PermAssistant + writeSuffix, PermRunbooks + writeSuffix},
	RoleTech:       {PermIssues, PermInfra + writeSuffix, PermNetwork + writeSuffix, PermStatus + writeSuffix, PermSLA, PermSources, PermAutomations + writeSuffix, PermAssistant + writeSuffix, PermRunbooks + writeSuffix, PermLogs},

	RoleBilling: {PermIssues, PermCustomers + writeSuffix, PermFinance + writeSuffix, PermRunbooks},
	RoleInfra:   {PermIssues, PermInfra + writeSuffix, PermStatus + writeSuffix, PermSLA, PermAutomations + writeSuffix, PermRunbooks + writeSuffix},
	RoleNetwork: {PermIssues, PermNetwork + writeSuffix, PermRunbooks},
}

// RoleCan reports whether a role holds a permission.
func RoleCan(role, perm string) bool {
	return perm != "" && (role == RoleAdmin || granted(rolePerms[role], perm))
}

// granted reports whether a list of permissions gives perm. "billing" is
// the former name of customers and finance together: it needs both.
func granted(held []string, perm string) bool {
	switch perm {
	case RoleBilling:
		return granted(held, PermCustomers) && granted(held, PermFinance)
	case RoleBilling + writeSuffix:
		return granted(held, PermCustomers+writeSuffix) && granted(held, PermFinance+writeSuffix)
	}
	return slices.Contains(held, perm) || slices.Contains(held, Write(perm))
}

// CheckRoles validates the roles of an account and removes duplicates.
func CheckRoles(roles []string) ([]string, error) {
	if len(roles) == 0 {
		return nil, errors.New("an account needs at least one role")
	}
	var out []string
	for _, r := range roles {
		if !slices.Contains(Roles, r) {
			return nil, fmt.Errorf("unknown role %q (known: %s)", r, strings.Join(Roles, ", "))
		}
		if !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out, nil
}
