package web

import (
	"slices"

	"github.com/kenyrb974/cairn/internal/store"
)

// The menu, in one table: an entry shows when the account may read its
// page. The server checks the same permission again on the page itself.

type navItem struct {
	Key   string // view.Nav of its pages
	URL   string
	Icon  string
	Label string
	Desc  string // under the page title and on hover: what it is for, without jargon
	Perm  string // "" for every account
}

type navGroup struct {
	Label string
	Items []navItem
}

var menu = []navGroup{
	{"", []navItem{
		{"dashboard", "/", "dashboard", "Tableau de bord", "L'essentiel de ton activité en un coup d'œil.", ""},
		{"anomalies", "/anomalies", "alert", "Anomalies", "Ce qui ne colle pas entre la facturation, les serveurs et le réseau, à corriger.", store.PermIssues},
		{"runbooks", runbooksPath, "book", "Procédures", "Quoi faire quand un problème arrive, étape par étape, et ce qui a déjà été fait.", store.PermRunbooks},
		{"assistant", assistantPath, "bulb", "Expliquer une panne", "Colle une erreur ou un journal : une IA propose des causes possibles et quoi vérifier.", store.PermAssistant},
		{"changes", "/changements", "refresh", "Changements", "Ce qui est apparu, a disparu ou a changé depuis un jour, une semaine ou un mois.", ""},
		{"search", "/recherche", "search", "Rechercher", "Retrouver un client, un service, un serveur ou une adresse.", ""},
	}},
	{"Clients", []navItem{
		{"customers", "/facturation/clients", "users", "Clients", "Qui sont tes clients et ce qu'ils ont chez toi.", store.PermCustomers},
		{"services", "/facturation/services", "receipt", "Services", "Ce que tu vends à chaque client : statut, échéance, suspension.", store.PermCustomers},
		{"tickets", ticketsPath, "chat", "Tickets", "Les demandes de tes clients, avec leurs services à côté.", store.PermTickets},
		{"growth", "/facturation/croissance", "chart", "Croissance", "Qui arrive, qui part, et combien de temps tes clients restent.", store.PermCustomers},
	}},
	{"Comptabilité", []navItem{
		{"finance", "/facturation/rentabilite", "chart", "Rentabilité", "Ce que tu gagnes et ce que tu dépenses, mois par mois.", store.PermFinance},
		{"prices", "/facturation/prix", "receipt", "Offres et prix", "Ce que chaque offre te coûte, à quel prix la vendre et ce qu'il te reste.", store.PermFinance},
		{"payables", "/facturation/a-payer", "clock", "À payer", "Ce que tu dois payer, et pour quand.", store.PermFinance},
		{"contributions", "/facturation/cotisations", "shield", "Cotisations", "Ce que tu dois déclarer à l'URSSAF, et avant quand.", store.PermFinance},
		{"invoices", invoicesPath, "receipt", "Factures", "Toutes les factures de tes clients : payées, à payer, remboursées.", store.PermFinance},
		{"debtors", "/facturation/impayes", "alert", "Impayés clients", "Les clients qui te doivent de l'argent, les plus en retard d'abord.", store.PermFinance},
		{"settlements", "/facturation/reglements", "check", "Règlements", "Chaque somme payée ou reçue, et par quel moyen.", store.PermFinance},
		{"bank", "/facturation/banque", "receipt", "Banque", "Tes relevés bancaires, comparés à ce qui est inscrit dans Cairn.", store.PermFinance},
		{"ledger", "/facturation/livre", "book", "Recettes et achats", "Chaque paiement reçu et chaque achat, dans l'ordre.", store.PermFinance},
	}},
	{"Technique", []navItem{
		{"servers", "/infra/serveurs", "server", "Serveurs des clients", "Les serveurs créés pour tes clients dans les panels.", store.PermInfra},
		{"infrastructure", "/infra/nodes", "cpu", "Machines", "Les machines qui hébergent tes clients, et la place qu'il y reste.", store.PermInfra},
		{"performance", performancePath, "pulse", "Performances", "Ce que tes machines consomment, maintenant et depuis un an.", store.PermInfra},
		{"capacity", "/infra/capacite", "chart", "Place restante", "Ce que tu peux encore vendre sur chaque machine.", store.PermInfra},
		{"backups", "/infra/sauvegardes", "archive", "Sauvegardes", "Ce qui est sauvegardé, depuis quand, et ce qui a échoué.", store.PermInfra},
		{"transfers", transfersPath, "arrow", "Transferts", "Copier un serveur sur un autre, vérifier, puis garder ou revenir en arrière.", store.PermInfra},
		{"logs", logsPath, "terminal", "Logs", "Chercher une erreur ou un mot dans les journaux de tes machines et de leurs services.", store.PermLogs},
		{"network", "/reseau", "globe", "Domaines et réseau", "Tes noms de domaine, leurs adresses et tes tunnels.", store.PermNetwork},
		{"expiry", "/reseau/expirations", "clock", "Expirations", "Tes noms de domaine et tes certificats, avec leur date de fin.", store.PermNetwork},
		{"addresses", addressesPath, "pin", "Adresses IP", "Tes plages d'adresses : ce qui est libre, utilisé ou réservé, et par qui.", store.PermNetwork},
		{"cloudflare", "/reseau/cloudflare", "link", "Comptes Cloudflare", "Les comptes Cloudflare que Cairn lit.", store.PermNetwork},
	}},
	{"Communication", []navItem{
		{"status", "/infra/statut", "pulse", "Page de statut", "Ce que tes clients voient sur l'état de tes services.", store.PermStatus},
		{"notices", "/infra/annonces", "megaphone", "Annonces et incidents", "Prévenir tes clients d'une panne, d'une maintenance ou d'une nouveauté.", store.PermStatus},
	}},
	{"Réglages", []navItem{
		{"settings", "/systeme/reglages", "sliders", "Configuration", "Brancher tes outils, choisir ce que Cairn fait seul et où partent les alertes.", store.PermSettings},
		{"selfbackup", selfBackupPath, "archive", "Sauvegarde de Cairn", "Une copie chiffrée de tout Cairn, pour le remettre en route après une panne.", store.PermSettings},
		{"automations", automationsPath, "play", "Automatisations", "Dire à Cairn : quand il se passe ceci, préviens-moi.", store.PermAutomations},
		{"users", "/systeme/comptes", "user", "Équipe et rôles", "Qui a accès à Cairn, et ce que chacun peut voir et faire.", store.PermUsers},
		{"portal", "/systeme/espace-client", "globe", "Espace client", "Le site où tes clients consultent leurs services, séparé de Cairn.", store.PermUsers},
		{"audit", "/systeme/journal", "history", "Historique des actions", "Qui a fait quoi, et quand.", store.PermAudit},
		{"sources", "/systeme/sources", "plug", "Systèmes connectés", "Les outils que Cairn lit : facturation, panels, réseau, sauvegardes.", store.PermSources},
		{"extensions", "/systeme/extensions", "plug", "Extensions", "Des programmes ajoutés à Cairn, isolés, qui ne voient que ce que tu approuves.", store.PermExtensions},
		{"tokens", "/systeme/jetons", "key", "Jetons d'API", "Les accès donnés à d'autres logiciels.", store.PermTokens},
		{"api", "/systeme/api", "code", "Documentation API", "Pour brancher un autre logiciel sur Cairn.", store.PermTokens},
	}},
}

var proposalsItem = navItem{"proposals", proposalsPath, "check", "Demandes à approuver", proposalsDesc, ""}

// Menu lists what this account may open.
func (v *viewer) Menu() []navGroup {
	var out []navGroup
	for i, g := range menu {
		items := slices.DeleteFunc(slices.Clone(g.Items), func(it navItem) bool {
			return it.Perm != "" && !v.CanRead(it.Perm) || slices.Contains(v.hidden, it.Key)
		})
		if i == 0 && v.asked { // most installations have no extension that asks
			items = slices.Insert(items, 1, proposalsItem)
		}
		if len(items) > 0 {
			out = append(out, navGroup{g.Label, items})
		}
	}
	if len(v.screens) > 0 {
		out = append(out, navGroup{"Extensions", v.screens})
	}
	return out
}

// navDesc is the sentence of a menu page, "" for the other pages.
func navDesc(path string) string {
	for _, g := range menu {
		for _, it := range g.Items {
			if it.URL == path {
				return it.Desc
			}
		}
	}
	return ""
}

// --- roles -------------------------------------------------------------------

type roleInfo struct {
	ID, Label, Desc string
}

var roleInfos = []roleInfo{
	{store.RoleCEO, "CEO", "Voit toute l'activité, chiffres compris. Agit sur les clients, la comptabilité et les annonces."},
	{store.RoleAccountant, "Comptable", "La comptabilité, et la fiche des clients en lecture. Rien de technique."},
	{store.RoleStaff, "Staff", "Aide les clients : suspendre, réactiver, publier une annonce. Ne voit aucun chiffre."},
	{store.RoleTech, "Technicien", "Serveurs, machines, logs, réseau et page de statut. Ne voit ni les fiches clients ni les chiffres."},
	{store.RoleAdmin, "Administrateur", "Tout, y compris les comptes de l'équipe et les jetons d'API."},
	{store.RoleBilling, "Facturation", "Clients, services et comptabilité, avec toutes leurs actions."},
	{store.RoleInfra, "Infra", "Serveurs, machines, sauvegardes et page de statut, avec toutes leurs actions."},
	{store.RoleNetwork, "Réseau", "Domaines et réseau seulement."},
}

// roleNames gives the French labels of roles, in the order of roleInfos.
func roleNames(roles []string) []string {
	var out []string
	for _, ri := range roleInfos {
		if slices.Contains(roles, ri.ID) {
			out = append(out, ri.Label)
		}
	}
	return out
}

// rolesWith names the job roles that hold a permission.
func rolesWith(perm string) []string {
	var ids []string
	for _, r := range store.JobRoles {
		if store.RoleCan(r, perm) {
			ids = append(ids, r)
		}
	}
	return roleNames(ids)
}

// areas are the lines of the "who can do what" tables.
var areas = []struct{ Label, Perm string }{
	{"Anomalies", store.PermIssues},
	{"Clients et services", store.PermCustomers},
	{"Tickets des clients", store.PermTickets},
	{"Comptabilité et chiffres", store.PermFinance},
	{"Serveurs, machines, sauvegardes", store.PermInfra},
	{"Logs des machines", store.PermLogs},
	{"Domaines et réseau", store.PermNetwork},
	{"Page de statut et annonces", store.PermStatus},
	{"Historique des actions", store.PermAudit},
	{"Systèmes connectés", store.PermSources},
	{"Équipe et rôles", store.PermUsers},
	{"Extensions", store.PermExtensions},
	{"Automatisations", store.PermAutomations},
	{"Procédures", store.PermRunbooks},
	{"Explications par l'IA", store.PermAssistant},
	{"Jetons d'API", store.PermTokens},
	{"Configuration", store.PermSettings},
}

// Areas where there is nothing to act on: reading them is all there is.
var readOnlyAreas = []string{store.PermIssues, store.PermAudit, store.PermSources, store.PermLogs}

type accessRow struct {
	Label string
	Cells []string // "", "read" or "write"
}

func accessLevel(perm string, can func(string) bool) string {
	switch {
	case can(store.Write(perm)) && !slices.Contains(readOnlyAreas, perm):
		return "write"
	case can(perm):
		return "read"
	}
	return ""
}

// accessTable is read from the permissions themselves, so the page cannot
// say anything else than what the server enforces.
func accessTable(roles []string) []accessRow {
	var out []accessRow
	for _, a := range areas {
		row := accessRow{Label: a.Label}
		for _, role := range roles {
			row.Cells = append(row.Cells, accessLevel(a.Perm, func(p string) bool { return store.RoleCan(role, p) }))
		}
		out = append(out, row)
	}
	return out
}

// Access lists what this account may see and do.
func (v *viewer) Access() []accessRow {
	var out []accessRow
	for _, a := range areas {
		if l := accessLevel(a.Perm, v.User.Can); l != "" {
			out = append(out, accessRow{a.Label, []string{l}})
		}
	}
	return out
}
