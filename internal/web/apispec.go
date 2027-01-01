package web

import (
	"net/http"
	"net/netip"
	"reflect"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/action"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
)

type apiParam struct {
	Name, Desc string
	Enum       []string
}

type apiRoute struct {
	Method  string // "" is GET
	Path    string
	Scope   string // "" with Public, or any valid token when empty
	Public  bool
	Summary string
	Params  []apiParam
	List    bool // paginated: data + meta
	Out     any  // response type, for the schema
	In      any  // request body (POST), for the schema
	Created bool // answers 201
	Text    bool // answers plain text
	Handler apiHandlerFunc
}

func (rt apiRoute) method() string {
	if rt.Method == "" {
		return http.MethodGet
	}
	return rt.Method
}

var (
	pQ      = apiParam{Name: "q", Desc: "recherche plein texte, insensible à la casse"}
	pSource = apiParam{Name: "source", Desc: "nom du système dans Cairn, ex. main"}
	pLink   = apiParam{Name: "link", Desc: "lien service ↔ serveur", Enum: []string{"safe", "probable", "none", "issues"}}
)

// apiRoutes is the single table behind the router and the OpenAPI document.
func (s *Server) apiRoutes() []apiRoute {
	return []apiRoute{
		{Path: "/api/v1/openapi.json", Public: true, Summary: "Ce document (OpenAPI 3.1)", Handler: s.apiSpec},
		{Path: "/api/v1/status", Summary: "Version, fraîcheur de l'inventaire, sources et jeton utilisé", Out: statusOut{}, Handler: s.apiStatus},
		{Path: "/api/v1/health", Summary: "État de chaque partie de Cairn, sans détail, pour un outil de surveillance",
			Params: []apiParam{{Name: "fail", Desc: "répond 503 à partir de cet état", Enum: []string{"warn", "bad"}}}, Out: healthOut{}, Handler: s.apiHealth},
		{Path: "/api/v1/stats", Summary: "Compteurs par source et nombre d'anomalies par gravité", Out: statsOut{}, Handler: s.apiStats},
		{Path: "/api/v1/metrics", Text: true, Summary: "Chiffres au format texte de Prometheus : état de Cairn et des systèmes, anomalies, compteurs ; avec le droit infra, sauvegardes et machines",
			Params: []apiParam{{Name: "servers", Desc: "ajoute les mesures des serveurs des panels", Enum: []string{"1"}}}, Handler: s.apiMetrics},
		{Path: "/api/v1/customers", Scope: store.PermCustomers, Summary: "Clients de la facturation", List: true, Params: []apiParam{pQ, pSource}, Out: customerOut{}, Handler: s.apiCustomers},
		{Path: "/api/v1/customers/{ref}", Scope: store.PermCustomers, Summary: "Un client, ses services et ses anomalies", Out: customerDetail{}, Handler: s.apiCustomer},
		{Path: "/api/v1/services", Scope: store.PermCustomers, Summary: "Services de la facturation avec leur serveur lié", List: true,
			Params: []apiParam{pQ, pSource, {Name: "status", Desc: "statut", Enum: []string{"active", "suspended", "pending", "expired", "cancelled"}}, pLink}, Out: serviceOut{}, Handler: s.apiServices},
		{Path: "/api/v1/services/{ref}", Scope: store.PermCustomers, Summary: "Un service et ses anomalies", Out: serviceDetail{}, Handler: s.apiService},
		{Path: "/api/v1/servers", Scope: store.ScopeInfra, Summary: "Serveurs des panels avec leur service lié", List: true,
			Params: []apiParam{pQ, pSource, {Name: "state", Desc: "état", Enum: []string{"running", "suspended"}}, {Name: "node", Desc: "référence du node, ex. pterodactyl:eu:1"}, pLink}, Out: serverOut{}, Handler: s.apiServers},
		{Path: "/api/v1/servers/{ref}", Scope: store.ScopeInfra, Summary: "Un serveur et ses anomalies", Out: serverDetail{}, Handler: s.apiServer},
		{Path: "/api/v1/nodes", Scope: store.ScopeInfra, Summary: "Nodes des panels et hôtes des hyperviseurs ; coût mensuel avec le droit finance", List: true,
			Params: []apiParam{{Name: "kind", Desc: "famille de la source", Enum: []string{"panel", "hypervisor"}}}, Out: nodeOut{}, Handler: s.apiNodes},
		{Path: "/api/v1/vms", Scope: store.ScopeInfra, Summary: "VM et conteneurs Proxmox", List: true,
			Params: []apiParam{pQ, {Name: "state", Desc: "état ; les modèles ne sortent qu'avec template", Enum: []string{"running", "stopped", "template"}}, {Name: "host", Desc: "hôte Proxmox"}}, Out: core.VM{}, Handler: s.apiVMs},
		{Path: "/api/v1/usage", Scope: store.ScopeInfra, Summary: "Ce que consomment les hôtes, VM, conteneurs, stockages et serveurs des panels, à la dernière mesure", List: true,
			Params: []apiParam{{Name: "kind", Desc: "type de machine", Enum: []string{"node", "vm", "ct", "storage", "server"}}}, Out: usageOut{}, Handler: s.apiUsage},
		{Path: "/api/v1/usage/{ref}", Scope: store.ScopeInfra, Summary: "Historique d'une machine : moyenne et pic de chaque tranche de temps",
			Params: []apiParam{{Name: "period", Desc: "durée", Enum: []string{"24h", "7d", "30d", "1y"}}}, Out: usageHistoryOut{}, Handler: s.apiUsageOf},
		{Path: "/api/v1/stops", Scope: store.ScopeInfra, Summary: "Arrêts des machines et des serveurs, avec leur cause quand le système la connaît, du plus récent au plus ancien", List: true,
			Params: []apiParam{{Name: "period", Desc: "durée, 7d par défaut", Enum: []string{"24h", "7d", "30d", "90d"}}, {Name: "cause", Desc: "cause", Enum: []string{"unexpected", "asked", "planned", "unknown"}}, {Name: "machine", Desc: "référence de la machine ou du serveur"}}, Out: stopOut{}, Handler: s.apiStops},
		{Path: "/api/v1/backups", Scope: store.ScopeInfra, Summary: "Sauvegardes de toutes les sources, de la plus récente à la plus ancienne", List: true,
			Params: []apiParam{pQ, pSource, {Name: "state", Desc: "état", Enum: []string{"ok", "failed", "running"}}, {Name: "target", Desc: "rattachement à une VM ou un serveur", Enum: []string{"linked", "unlinked"}}, {Name: "age", Desc: "ancienneté", Enum: []string{"24h", "7d", "30d+"}}}, Out: backupRow{}, Handler: s.apiBackups},
		{Path: "/api/v1/backups/coverage", Scope: store.ScopeInfra, Summary: "Dernière sauvegarde de chaque VM, conteneur et serveur ; problèmes d'abord", List: true,
			Params: []apiParam{pQ, {Name: "state", Desc: "état", Enum: []string{"failed", "stale", "ok", "uncovered"}}}, Out: coverageRow{}, Handler: s.apiBackupCoverage},
		{Path: "/api/v1/status-page", Scope: store.PermStatus, Summary: "Page de statut : composants publics et internes, état et disponibilité sur 90 jours", Out: statusPageOut{}, Handler: s.apiStatusPage},
		{Path: "/api/v1/notices", Scope: store.PermStatus, Summary: "Annonces, maintenances et incidents, publics et internes, du plus récent au plus ancien", List: true,
			Params: []apiParam{{Name: "kind", Desc: "type", Enum: []string{"announcement", "maintenance", "incident"}}, {Name: "phase", Desc: "moment", Enum: []string{"scheduled", "active", "finished", "cancelled"}}}, Out: noticeOut{}, Handler: s.apiNotices},
		{Path: "/api/v1/sla", Scope: store.PermSLA, Summary: "Disponibilité promise et mesurée, par engagement et par composant, pour un mois. Les durées sont en secondes ; availability est absent si rien n'a été mesuré", List: true,
			Params: []apiParam{{Name: "month", Desc: "mois, ex. 2026-12 (par défaut : le mois en cours)"}}, Out: slaOut{}, Handler: s.apiSLA},
		{Path: "/api/v1/dns/zones", Scope: store.ScopeNetwork, Summary: "Zones DNS", List: true, Out: core.Zone{}, Handler: s.apiZones},
		{Path: "/api/v1/dns/records", Scope: store.ScopeNetwork, Summary: "Enregistrements A et AAAA", List: true,
			Params: []apiParam{pQ, {Name: "zone", Desc: "nom de zone"}, {Name: "proxied", Desc: "via le proxy Cloudflare", Enum: []string{"yes", "no"}}, {Name: "issues", Desc: "seulement ceux qui ont une anomalie", Enum: []string{"1"}}}, Out: dnsOut{}, Handler: s.apiDNS},
		{Path: "/api/v1/hostnames", Scope: store.ScopeNetwork, Summary: "Sous-domaines avec leur tunnel, leur serveur et leur service ; client avec le droit billing", List: true,
			Params: []apiParam{pQ, {Name: "zone", Desc: "nom de zone"}, {Name: "via", Desc: "chemin suivi", Enum: []string{"tunnel", "proxy", "direct", "external", "none"}}, {Name: "owner", Desc: "rattachement à un service", Enum: []string{"linked", "probable", "shared", "none", "node"}}, {Name: "tunnel", Desc: "référence du tunnel, ex. cloudflare:cf:<id>"}, {Name: "issues", Desc: "seulement ceux à vérifier", Enum: []string{"1"}}}, Out: hostOut{}, Handler: s.apiHosts},
		{Path: "/api/v1/tunnels", Scope: store.ScopeNetwork, Summary: "Tunnels Cloudflare et leurs routes", List: true, Out: core.Tunnel{}, Handler: s.apiTunnels},
		{Path: "/api/v1/drift", Scope: store.PermIssues, Summary: "Anomalies, avec les compteurs et les règles non évaluées", List: true,
			Params: []apiParam{pQ, {Name: "severity", Desc: "gravité", Enum: []string{"high", "medium", "low", "info"}}, {Name: "code", Desc: "code de règle, ex. D01"}}, Out: findingOut{}, Handler: s.apiDrift},
		{Path: "/api/v1/drift/rules", Scope: store.PermIssues, Summary: "Règles d'anomalies, constats et état d'évaluation", List: true, Out: ruleOut{}, Handler: s.apiRules},
		{Path: "/api/v1/finance/report", Scope: store.PermFinance, Summary: "Rentabilité mois par mois : CA, URSSAF, CFE, charges, résultat, seuil",
			Params: []apiParam{{Name: "year", Desc: "année civile (défaut : l'année en cours)"}, {Name: "from", Desc: "premier mois AAAA-MM, à la place de year"}, {Name: "to", Desc: "dernier mois AAAA-MM"},
				{Name: "node", Desc: "machine de la configuration des finances"}, {Name: "offer", Desc: "offre de la configuration des finances"}, {Name: "source", Desc: "source de facturation, ex. clientxcms:main"}, {Name: "category", Desc: "catégorie de charges"}}, Out: reportOut{}, Handler: s.apiReport},
		{Path: "/api/v1/finance/ledger", Scope: store.PermFinance, Summary: "Livre des recettes ou registre des achats, dans l'ordre du livre", List: true,
			Params: []apiParam{{Name: "kind", Desc: "registre", Enum: []string{"receipt", "purchase", "levy"}}, {Name: "from", Desc: "premier jour AAAA-MM-JJ"}, {Name: "to", Desc: "dernier jour AAAA-MM-JJ"}, pQ}, Out: finance.Entry{}, Handler: s.apiLedger},
		{Path: "/api/v1/finance/prices", Scope: store.PermFinance, Summary: "Offres : coût, prix calculé, prix retenu (forcé ou calculé) et ce qu'il en reste, par mois", List: true, Out: finance.Quote{}, Handler: s.apiPrices},
		{Path: "/api/v1/finance/forecast", Scope: store.PermFinance, Summary: "Prévision de trésorerie : solde attendu à la fin de chaque mois, mouvements prévus et point le plus bas",
			Params: []apiParam{{Name: "months", Desc: "mois complets après celui en cours", Enum: []string{"3", "6", "12"}}}, Out: forecastOut{}, Handler: s.apiForecast},
		{Path: "/api/v1/finance/checks", Scope: store.PermFinance, Summary: "Incohérences entre les services, les factures et les paiements reçus", Out: finance.CheckReport{}, Handler: s.apiChecks},
		{Path: "/api/v1/finance/machines", Scope: store.PermFinance, Summary: "Rentabilité de chaque machine, par mois, d'après ce que paient ses services actifs ; un nom vide : services sans machine connue", List: true,
			Out: finance.MachineResult{}, Handler: s.apiMachineResults},
		{Path: "/api/v1/finance/offers", Scope: store.PermFinance, Summary: "Rentabilité de chaque offre, catégorie et service actif, par mois, part de la machine comprise ; et ce que coûte la place non vendue",
			Out: finance.OfferReport{}, Handler: s.apiOfferResults},
		{Path: "/api/v1/finance/dues", Scope: store.PermFinance, Summary: "Échéances : ce qu'il faut payer (URSSAF, CFE, fournisseurs) et les paiements attendus saisis dans Cairn", List: true,
			Params: []apiParam{{Name: "state", Desc: "état", Enum: []string{"late", "open", "partial", "paid", "skipped"}}}, Out: finance.Due{}, Handler: s.apiDues},
		{Path: "/api/v1/finance/invoices", Scope: store.PermFinance, Summary: "Factures des systèmes de facturation : à payer, payées, remboursées", List: true,
			Params: []apiParam{{Name: "state", Desc: "état ; owed = pas encore payée, given = remboursée en tout ou en partie", Enum: []string{"owed", "given", "late", "open", "paid", "part_refunded", "refunded"}}, pQ}, Out: finance.Invoice{}, Handler: s.apiInvoices},
		{Path: "/api/v1/finance/debtors", Scope: store.PermFinance, Summary: "Clients qui doivent encore payer, les plus en retard d'abord", List: true, Out: finance.Debtor{}, Handler: s.apiDebtors},
		{Path: "/api/v1/finance/monthly.zip", Scope: store.PermFinance, Summary: "Dossier du mois en zip : un rapport et des tableaux CSV, selon le contenu choisi dans la console",
			Params: []apiParam{{Name: "month", Desc: "mois, ex. 2026-11 (par défaut : le dernier mois fini)"}}, Handler: s.apiMonthly},
		{Path: "/api/v1/finance/verify", Scope: store.PermFinance, Summary: "Vérifie que le registre n'a été ni modifié ni amputé", Out: verifyOut{}, Handler: s.apiVerify},
		{Method: http.MethodPost, Path: "/api/v1/services/{ref}/suspend", Scope: store.PermCustomers + ":write", In: actionIn{}, Out: actionResult{},
			Summary: "Suspend un service : facturation, vérification, puis panel si besoin (confirm_server et droit infra:write)", Handler: s.apiAction(action.Suspend)},
		{Method: http.MethodPost, Path: "/api/v1/services/{ref}/unsuspend", Scope: store.PermCustomers + ":write", In: actionIn{}, Out: actionResult{},
			Summary: "Réactive un service, mêmes étapes que la suspension", Handler: s.apiAction(action.Unsuspend)},
		{Method: http.MethodPost, Path: "/api/v1/finance/entries", Scope: store.PermFinance + ":write", In: entryInput{}, Out: finance.Entry{}, Created: true,
			Summary: "Inscrit une recette ou un achat (écriture chaînée, non modifiable)", Handler: s.apiEntryAdd},
		{Method: http.MethodPost, Path: "/api/v1/finance/entries/{seq}/cancel", Scope: store.PermFinance + ":write", In: cancelIn{}, Out: finance.Entry{}, Created: true,
			Summary: "Annule une écriture par contre-écriture ; confirm = le numéro retapé", Handler: s.apiEntryCancel},
		{Method: http.MethodPost, Path: "/api/v1/finance/entries/{seq}/refund", Scope: store.PermFinance + ":write", In: refundInput{}, Out: finance.Entry{}, Created: true,
			Summary: "Note un remboursement, partiel ou total, d'une recette ; known = remboursements déjà inscrits ; Cairn n'envoie pas d'argent", Handler: s.apiEntryRefund},
		{Method: http.MethodPost, Path: "/api/v1/finance/dues/{key}/pay", Scope: store.PermFinance + ":write", In: payInput{}, Out: finance.Entry{}, Created: true,
			Summary: "Note le paiement d'une échéance dans le livre ; Cairn n'envoie pas d'argent", Handler: s.apiDuePay},
		{Method: http.MethodPost, Path: "/api/v1/finance/sync", Scope: store.PermFinance + ":write", Out: syncResponse{},
			Summary: "Importe les factures payées de la facturation dans le livre (sans doublon)", Handler: s.apiSync},
		{Method: http.MethodPost, Path: "/api/v1/inventory/refresh", Scope: store.ScopeInfraWrite, Out: refreshOut{},
			Summary: "Relit toutes les sources et enregistre l'inventaire", Handler: s.apiRefresh},
		{Path: "/api/v1/extensions", Scope: store.PermExtensions, Summary: "Extensions installées, leur état et leurs permissions", List: true, Out: extensionOut{}, Handler: s.apiExtensions},
		{Path: "/api/v1/extensions/{ref}", Scope: store.PermExtensions, Summary: "Une extension", Out: extensionOut{}, Handler: s.apiExtension},
		{Path: "/api/v1/extensions/{ref}/data/{path...}", Scope: store.PermExtensions, Summary: "Réponse d'une extension, au format qu'elle choisit ; le jeton doit aussi avoir les droits de lecture qu'elle utilise", Handler: s.apiExtensionData},
		{Path: "/api/v1/audit", Scope: store.ScopeAudit, Summary: "Journal des actions, du plus récent au plus ancien", List: true,
			Params: []apiParam{{Name: "target", Desc: "cible exacte, ex. clientxcms:main:1234"}, {Name: "actor", Desc: "auteur exact, ex. alice ou automation:ram"}, {Name: "step", Desc: "étape", Enum: []string{"intent", "done", "failed", "unknown"}}, {Name: "since", Desc: "RFC 3339"}, {Name: "until", Desc: "RFC 3339 ; pour lire au-delà des 5 000 lignes les plus récentes"}}, Out: store.AuditEvent{}, Handler: s.apiAudit},
	}
}

// --- OpenAPI document ---------------------------------------------------------

type obj = map[string]any

func (s *Server) apiSpec(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	writeAPI(w, r, http.StatusOK, s.openAPI())
}

func (s *Server) openAPI() obj {
	schemas := obj{
		"Error": obj{"type": "object", "properties": obj{"error": obj{"type": "object", "properties": obj{
			"code": obj{"type": "string"}, "message": obj{"type": "string"}}}}},
		"Meta": obj{"type": "object", "properties": obj{
			"total": obj{"type": "integer"}, "page": obj{"type": "integer"}, "per_page": obj{"type": "integer"}, "pages": obj{"type": "integer"}}},
	}
	errResp := func(desc string) obj {
		return obj{"description": desc, "content": obj{"application/json": obj{"schema": obj{"$ref": "#/components/schemas/Error"}}}}
	}
	paths := obj{}
	for _, rt := range s.apiRoutes() {
		op := obj{"summary": rt.Summary, "operationId": opID(rt.method(), rt.Path)}
		var params []obj
		if strings.Contains(rt.Path, "{ref}") {
			params = append(params, obj{"name": "ref", "in": "path", "required": true,
				"description": "référence système:instance:id, ex. clientxcms:main:42", "schema": obj{"type": "string"}})
		}
		if strings.Contains(rt.Path, "{seq}") {
			params = append(params, obj{"name": "seq", "in": "path", "required": true,
				"description": "numéro de l'écriture dans le livre", "schema": obj{"type": "integer", "minimum": 1}})
		}
		if strings.Contains(rt.Path, "{path...}") {
			params = append(params, obj{"name": "path", "in": "path", "required": true, "description": "chemin défini par l'extension", "schema": obj{"type": "string"}})
		}
		if rt.In != nil {
			name := reflect.TypeOf(rt.In).Name()
			schemaOf(reflect.TypeOf(rt.In), schemas)
			op["requestBody"] = obj{"required": true, "content": obj{"application/json": obj{"schema": obj{"$ref": "#/components/schemas/" + name}}}}
		}
		for _, p := range rt.Params {
			sch := obj{"type": "string"}
			if len(p.Enum) > 0 {
				sch["enum"] = p.Enum
			}
			params = append(params, obj{"name": p.Name, "in": "query", "description": p.Desc, "schema": sch})
		}
		if rt.List {
			params = append(params,
				obj{"name": "page", "in": "query", "schema": obj{"type": "integer", "minimum": 1, "default": 1}},
				obj{"name": "per_page", "in": "query", "schema": obj{"type": "integer", "minimum": 1, "maximum": apiMaxPerPage, "default": apiDefaultPerPage}})
		}
		if params != nil {
			op["parameters"] = params
		}
		var body obj
		if rt.Out != nil {
			name := reflect.TypeOf(rt.Out).Name()
			schemaOf(reflect.TypeOf(rt.Out), schemas)
			body = obj{"$ref": "#/components/schemas/" + name}
			if rt.List {
				body = obj{"type": "object", "properties": obj{"data": obj{"type": "array", "items": body}, "meta": obj{"$ref": "#/components/schemas/Meta"}}}
			}
		} else {
			body = obj{"type": "object"}
		}
		code := "200"
		if rt.Created {
			code = "201"
		}
		content := obj{"application/json": obj{"schema": body}}
		if strings.HasSuffix(rt.Path, ".zip") {
			content = obj{"application/zip": obj{"schema": obj{"type": "string", "format": "binary"}}}
		}
		if rt.Text {
			content = obj{"text/plain": obj{"schema": obj{"type": "string"}}}
		}
		responses := obj{code: obj{"description": "OK", "content": content}}
		if rt.method() == http.MethodPost {
			responses["409"] = errResp("rien à faire, ou une autre action est en cours")
			responses["422"] = errResp("refusé : confirmation absente ou incorrecte, donnée invalide")
			responses["415"] = errResp("corps attendu en application/json")
		}
		if !rt.Public {
			op["security"] = []obj{{"bearer": []string{}}}
			if rt.Scope != "" {
				op["description"] = "Droit requis : " + rt.Scope
			}
			if rt.method() == http.MethodPost {
				op["description"] = op["description"].(string) + ". L'action est inscrite au journal d'audit au nom du jeton."
			}
			responses["400"] = errResp("paramètre invalide")
			responses["401"] = errResp("jeton absent, invalide, révoqué ou expiré")
			responses["403"] = errResp("droit manquant")
			responses["429"] = errResp("trop de requêtes")
		}
		if strings.Contains(rt.Path, "{ref}") {
			responses["404"] = errResp("absent du dernier inventaire")
		}
		op["responses"] = responses
		docPath := strings.Replace(rt.Path, "...}", "}", 1)
		item, _ := paths[docPath].(obj)
		if item == nil {
			item = obj{}
			paths[docPath] = item
		}
		item[strings.ToLower(rt.method())] = op
	}
	return obj{
		"openapi": "3.1.0",
		"info": obj{"title": "Cairn API", "version": "1", "license": obj{"name": "Apache-2.0", "identifier": "Apache-2.0"},
			"description": "API de Cairn. Jeton : Réglages › Jetons d'API dans la console, ou cairn token create -name OUTIL -scopes billing,infra, puis en-tête Authorization: Bearer <jeton>. " +
				"Droits : billing, infra, network, audit en lecture ; billing:write et infra:write pour agir. Plus fins : customers et finance (les deux moitiés de billing, avec :write), status, issues. Les actions (POST, corps JSON) demandent la même confirmation que la console et sont journalisées. " +
				"Montants en euros, chaînes décimales (\"12.50\"). Limite : 10 requêtes par seconde et par jeton."},
		"paths":      paths,
		"components": obj{"schemas": schemas, "securitySchemes": obj{"bearer": obj{"type": "http", "scheme": "bearer"}}},
	}
}

func opID(method, path string) string {
	p := strings.TrimPrefix(path, "/api/v1/")
	p = strings.NewReplacer("/{ref}", "_by_ref", "/{seq}", "_by_seq", "/{path...}", "", "/", "_", ".", "_").Replace(p)
	return strings.ToLower(method) + "_" + p
}

var (
	timeType  = reflect.TypeOf(time.Time{})
	addrType  = reflect.TypeOf(netip.Addr{})
	centsType = reflect.TypeOf(finance.Cents(0))
	dateType  = reflect.TypeOf(finance.Date{})
)

// schemaOf builds a JSON Schema from a Go type, following its json tags,
// and registers named structs under components.schemas.
func schemaOf(t reflect.Type, schemas obj) obj {
	switch t {
	case timeType:
		return obj{"type": "string", "format": "date-time"}
	case addrType:
		return obj{"type": "string", "description": "adresse IPv4 ou IPv6"}
	case centsType:
		return obj{"type": "string", "description": "montant en euros, ex. \"12.50\"", "pattern": `^-?\d+\.\d{2}$`}
	case dateType:
		return obj{"type": "string", "format": "date"}
	}
	switch t.Kind() {
	case reflect.Pointer:
		return schemaOf(t.Elem(), schemas)
	case reflect.String:
		return obj{"type": "string"}
	case reflect.Bool:
		return obj{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return obj{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return obj{"type": "number"}
	case reflect.Slice, reflect.Array:
		return obj{"type": "array", "items": schemaOf(t.Elem(), schemas)}
	case reflect.Map:
		return obj{"type": "object", "additionalProperties": schemaOf(t.Elem(), schemas)}
	case reflect.Interface:
		return obj{}
	case reflect.Struct:
		name := t.Name()
		if name != "" {
			if _, done := schemas[name]; done {
				return obj{"$ref": "#/components/schemas/" + name}
			}
			schemas[name] = obj{} // reserve, against recursion
		}
		props := obj{}
		addFields(t, props, schemas)
		sch := obj{"type": "object", "properties": props}
		if name == "" {
			return sch
		}
		schemas[name] = sch
		return obj{"$ref": "#/components/schemas/" + name}
	}
	return obj{}
}

func addFields(t reflect.Type, props obj, schemas obj) {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		if f.Anonymous && name == "" {
			ft := f.Type
			if ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct && ft != timeType && ft != dateType {
				addFields(ft, props, schemas)
				continue
			}
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		props[name] = schemaOf(f.Type, schemas)
	}
}
