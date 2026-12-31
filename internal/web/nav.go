package web

import (
	"slices"

	"github.com/kenyrb974/cairn/internal/store"
)

// The menu, in one table. An entry gathers the pages of one subject: they are
// tabs at the top of each other, so the menu stays short. A page shows when
// the account may read it, and the server checks the same permission again on
// the page itself.

type navItem struct {
	Key   string // view.Nav of its pages
	URL   string
	Icon  string
	Label string
	Desc  string // under the page title and on hover: what it is for, without jargon
	Perm  string // "" for every account
}

// navEntry is one line of the menu.
type navEntry struct {
	Label string
	Icon  string
	Pages []navItem
}

type navGroup struct {
	Label   string
	Desc    string // what its pages are about
	Entries []navEntry
}

// single is an entry with only one page.
func single(it navItem) navEntry { return navEntry{it.Label, it.Icon, []navItem{it}} }

// Pages lists the pages of every entry.
func (g navGroup) Pages() []navItem {
	var out []navItem
	for _, e := range g.Entries {
		out = append(out, e.Pages...)
	}
	return out
}

// URL is the first page this account may open.
func (e navEntry) URL() string { return e.Pages[0].URL }

// Current is the aria-current of the entry for the page named nav: "page" on
// its first page, "true" on the others, "" elsewhere.
func (e navEntry) Current(nav string) string {
	switch slices.IndexFunc(e.Pages, func(it navItem) bool { return it.Key == nav }) {
	case -1:
		return ""
	case 0:
		return "page"
	}
	return "true"
}

var menu = []navGroup{
	{"", "", []navEntry{
		single(navItem{"dashboard", "/", "dashboard", "Tableau de bord", "L'essentiel de ton activité en un coup d'œil.", ""}),
		{"À surveiller", "alert", []navItem{
			{"anomalies", "/anomalies", "alert", "Anomalies", "Ce qui ne colle pas entre la facturation, les serveurs et le réseau, à corriger.", store.PermIssues},
			{"changes", "/changements", "refresh", "Changements", "Ce qui est apparu, a disparu ou a changé depuis un jour, une semaine ou un mois.", ""},
			{"runbooks", runbooksPath, "book", "Procédures", "Quoi faire quand un problème arrive, étape par étape, et ce qui a déjà été fait.", store.PermRunbooks},
			{"assistant", assistantPath, "bulb", "Expliquer une panne", "Colle une erreur ou un journal : une IA propose des causes possibles et quoi vérifier.", store.PermAssistant},
		}},
		single(navItem{"search", "/recherche", "search", "Rechercher", "Retrouver un client, un service, un serveur ou une adresse, et voir à quoi sert chaque page.", ""}),
	}},
	{"Clients", "Qui ils sont, ce qu'ils ont, et ce que tu leur montres.", []navEntry{
		{"Clients", "users", []navItem{
			{"customers", "/facturation/clients", "users", "Clients", "Qui sont tes clients et ce qu'ils ont chez toi.", store.PermCustomers},
			{"growth", "/facturation/croissance", "chart", "Croissance", "Qui arrive, qui part, et combien de temps tes clients restent.", store.PermCustomers},
			{"churn", churnPath, "arrow", "Résiliations", "Quels services s'arrêtent, au bout de combien de temps, et dans quelles offres.", store.PermCustomers},
		}},
		single(navItem{"services", "/facturation/services", "receipt", "Services", "Ce que tu vends à chaque client : statut, échéance, suspension.", store.PermCustomers}),
		single(navItem{"tickets", ticketsPath, "chat", "Tickets", "Les demandes de tes clients, avec leurs services à côté.", store.PermTickets}),
		{"Statut et annonces", "megaphone", []navItem{
			{"status", "/infra/statut", "pulse", "Page de statut", "Ce que tes clients voient sur l'état de tes services.", store.PermStatus},
			{"notices", "/infra/annonces", "megaphone", "Annonces et incidents", "Prévenir tes clients d'une panne, d'une maintenance ou d'une nouveauté.", store.PermStatus},
			{"incidents", incidentsPath, "alert", "Centre d'incidents", "Suivre chaque panne du début au bilan : chronologie, clients touchés, suites à donner.", store.PermStatus},
			{"sla", slaPath, "shield", "Disponibilité promise", "Ce que tu as promis à tes clients (SLA), comparé à ce qui a été mesuré.", store.PermSLA},
		}},
		single(navItem{"portal", "/systeme/espace-client", "globe", "Espace client", "Le site où tes clients consultent leurs services, séparé de Cairn.", store.PermUsers}),
	}},
	{"Comptabilité", "L'argent qui entre et qui sort.", []navEntry{
		{"Rentabilité et prix", "chart", []navItem{
			{"finance", "/facturation/rentabilite", "chart", "Rentabilité", "Ce que tu gagnes et ce que tu dépenses, mois par mois.", store.PermFinance},
			{"machines", machineProfitPath, "cpu", "Par machine", "Ce que chaque machine rapporte, ce qu'elle coûte, et combien de clients il lui manque.", store.PermFinance},
			{"offers", offerProfitPath, "receipt", "Par offre", "Ce que chaque offre et chaque service te laissent vraiment, machine payée.", store.PermFinance},
			{"prices", "/facturation/prix", "receipt", "Offres et prix", "Ce que chaque offre te coûte, à quel prix la vendre et ce qu'il te reste.", store.PermFinance},
			{"simulation", simulationPath, "bulb", "Simulation", "Essayer un nouveau prix ou une promotion avant de te lancer.", store.PermFinance},
			{"cash", cashPath, "clock", "Trésorerie", "Ce qu'il devrait y avoir sur tes comptes dans les mois qui viennent.", store.PermFinance},
			{"monthly", monthlyPath, "book", "Dossier du mois", "Le rapport du mois et les tableaux pour ton comptable, à télécharger.", store.PermFinance},
		}},
		{"Factures clients", "receipt", []navItem{
			{"invoices", invoicesPath, "receipt", "Factures", "Toutes les factures de tes clients : payées, à payer, remboursées.", store.PermFinance},
			{"debtors", "/facturation/impayes", "alert", "Impayés clients", "Les clients qui te doivent de l'argent, les plus en retard d'abord.", store.PermFinance},
			{"controls", controlsPath, "search", "Contrôles", "Ce qui ne colle pas entre tes services, tes factures et les paiements reçus.", store.PermFinance},
		}},
		{"À payer", "clock", []navItem{
			{"payables", "/facturation/a-payer", "clock", "À payer", "Ce que tu dois payer, et pour quand.", store.PermFinance},
			{"contributions", "/facturation/cotisations", "shield", "Cotisations", "Ce que tu dois déclarer à l'URSSAF, et avant quand.", store.PermFinance},
		}},
		{"Paiements et banque", "book", []navItem{
			{"ledger", "/facturation/livre", "book", "Recettes et achats", "Chaque paiement reçu et chaque achat, dans l'ordre.", store.PermFinance},
			{"settlements", "/facturation/reglements", "check", "Règlements", "Chaque somme payée ou reçue, et par quel moyen.", store.PermFinance},
			{"bank", "/facturation/banque", "receipt", "Banque", "Tes relevés bancaires, comparés à ce qui est inscrit dans Cairn.", store.PermFinance},
		}},
	}},
	{"Mes machines", "Tes hôtes : les machines que tu possèdes ou loues.", []navEntry{
		{"Machines et place", "cpu", []navItem{
			{"infrastructure", "/infra/nodes", "cpu", "Machines", "Tes propres machines, celles que tu possèdes ou loues : les serveurs des clients tournent dessus.", store.PermInfra},
			{"capacity", "/infra/capacite", "chart", "Place restante", "Ce que tu peux encore vendre sur chaque machine.", store.PermInfra},
			{"needs", needsPath, "clock", "Besoins à venir", "Quand il n'y aura plus de place, et combien de machines commander.", store.PermInfra},
			{"emptying", emptyingPath, "archive", "Machines à vider", "Les machines peu utilisées, et où iraient leurs serveurs si tu en vidais une.", store.PermInfra},
		}},
		{"Performances et logs", "pulse", []navItem{
			{"performance", performancePath, "pulse", "Performances", "Ce que tes machines consomment, maintenant et depuis un an.", store.PermInfra},
			{"stops", stopsPath, "refresh", "Arrêts et redémarrages", "Les serveurs et machines qui s'arrêtent sans que personne ne l'ait demandé.", store.PermInfra},
			{"agents", agentsPath, "cpu", "Agents", "Un petit programme à installer sur une machine pour voir ses températures et tous ses disques.", store.PermInfra},
			{"logs", logsPath, "terminal", "Logs", "Chercher une erreur ou un mot dans les journaux de tes machines et de leurs services.", store.PermLogs},
		}},
	}},
	{"Serveurs des clients", "Les serveurs vendus à tes clients. Ils tournent sur tes machines.", []navEntry{
		{"Serveurs et transferts", "server", []navItem{
			{"servers", "/infra/serveurs", "server", "Serveurs des clients", "Les serveurs vendus à tes clients, créés dans les panels : ils tournent sur tes machines.", store.PermInfra},
			{"transfers", transfersPath, "arrow", "Transferts", "Copier un serveur sur un autre, vérifier, puis garder ou revenir en arrière.", store.PermInfra},
		}},
		single(navItem{"backups", "/infra/sauvegardes", "archive", "Sauvegardes", "Ce qui est sauvegardé, depuis quand, et ce qui a échoué.", store.PermInfra}),
	}},
	{"Réseau", "Les noms et les adresses qui mènent à tes serveurs.", []navEntry{
		{"Domaines", "globe", []navItem{
			{"network", "/reseau", "globe", "Domaines et réseau", "Tes noms de domaine, leurs adresses et tes tunnels.", store.PermNetwork},
			{"expiry", "/reseau/expirations", "clock", "Expirations", "Tes noms de domaine et tes certificats, avec leur date de fin.", store.PermNetwork},
			{"checks", checksPath, "pulse", "Surveillance", "Les sites, ports et noms DNS que Cairn contacte chaque minute, pour te prévenir quand ils ne répondent plus.", store.PermNetwork},
			{"cloudflare", "/reseau/cloudflare", "link", "Comptes Cloudflare", "Les comptes Cloudflare que Cairn lit.", store.PermNetwork},
		}},
		single(navItem{"addresses", addressesPath, "pin", "Adresses IP", "Tes plages d'adresses : ce qui est libre, utilisé ou réservé, et par qui.", store.PermNetwork}),
		single(navItem{"netguard", netguardPath, "shield", "Séparation des serveurs", "Empêcher les serveurs de deux clients de se joindre sur une même machine.", store.PermInfra}),
	}},
	{"Réglages", "Comment Cairn marche, et qui y a accès.", []navEntry{
		single(navItem{"settings", "/systeme/reglages", "sliders", "Configuration", "Brancher tes outils, choisir ce que Cairn fait seul et où partent les alertes.", store.PermSettings}),
		single(navItem{"automations", automationsPath, "play", "Automatisations", "Dire à Cairn : quand il se passe ceci, préviens-moi.", store.PermAutomations}),
		{"Équipe et rôles", "user", []navItem{
			{"users", "/systeme/comptes", "user", "Équipe et rôles", "Qui a accès à Cairn, et ce que chacun peut voir et faire.", store.PermUsers},
			{"audit", "/systeme/journal", "history", "Historique des actions", "Qui a fait quoi, et quand.", store.PermAudit},
		}},
		{"Outils reliés", "plug", []navItem{
			{"sources", "/systeme/sources", "plug", "Systèmes connectés", "Les outils que Cairn lit : facturation, panels, réseau, sauvegardes.", store.PermSources},
			{"extensions", "/systeme/extensions", "plug", "Extensions", "Des programmes ajoutés à Cairn, isolés, qui ne voient que ce que tu approuves.", store.PermExtensions},
			{"tokens", "/systeme/jetons", "key", "Jetons d'API", "Les accès donnés à d'autres logiciels.", store.PermTokens},
			{"api", "/systeme/api", "code", "Documentation API", "Pour brancher un autre logiciel sur Cairn.", store.PermTokens},
		}},
		{"État et sauvegarde", "archive", []navItem{
			{"health", healthPath, "pulse", "État de Cairn", "Ce qui marche dans Cairn lui-même : sa base, ses lectures, ses tâches, ses alertes.", store.PermSettings},
			{"selfbackup", selfBackupPath, "archive", "Sauvegarde de Cairn", "Une copie chiffrée de tout Cairn, pour le remettre en route après une panne.", store.PermSettings},
		}},
	}},
}

var proposalsItem = navItem{"proposals", proposalsPath, "check", "Demandes à approuver", proposalsDesc, ""}

// Menu lists what this account may open.
func (v *viewer) Menu() []navGroup {
	var out []navGroup
	for i, g := range menu {
		var entries []navEntry
		for _, e := range g.Entries {
			pages := slices.DeleteFunc(slices.Clone(e.Pages), func(it navItem) bool {
				return it.Perm != "" && !v.CanRead(it.Perm) || slices.Contains(v.hidden, it.Key)
			})
			switch len(pages) {
			case 0:
			case 1: // the only page left names the entry
				entries = append(entries, single(pages[0]))
			default:
				entries = append(entries, navEntry{e.Label, e.Icon, pages})
			}
		}
		if i == 0 && v.asked { // most installations have no extension that asks
			entries = slices.Insert(entries, 1, single(proposalsItem))
		}
		if len(entries) > 0 {
			out = append(out, navGroup{g.Label, g.Desc, entries})
		}
	}
	if len(v.screens) > 0 {
		g := navGroup{Label: "Extensions"}
		for _, it := range v.screens {
			g.Entries = append(g.Entries, single(it))
		}
		out = append(out, g)
	}
	return out
}

// Tabs lists the pages that share the menu entry of the page at path, nil
// when it is alone or is not itself in the menu.
func (v *viewer) Tabs(path string) []navItem {
	for _, g := range v.Menu() {
		for _, e := range g.Entries {
			if len(e.Pages) > 1 && slices.ContainsFunc(e.Pages, func(it navItem) bool { return it.URL == path }) {
				return e.Pages
			}
		}
	}
	return nil
}

// navDesc is the sentence of a menu page, "" for the other pages.
func navDesc(path string) string {
	for _, g := range menu {
		for _, it := range g.Pages() {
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
	{"Page de statut, annonces et incidents", store.PermStatus},
	{"Disponibilité promise (SLA)", store.PermSLA},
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
