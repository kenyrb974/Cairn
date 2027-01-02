package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tasks"
)

// Configuration space, for administrators: what cairn.json, tasks.json and
// finance.json hold can be set here (see package settings). A stored secret
// is never sent back to a page.

const (
	settingsHome = "/systeme/reglages"
	sourcesPath  = settingsHome + "/systemes"
	tasksPath    = settingsHome + "/taches"
	alertsPath   = settingsHome + "/alertes"
	financePath  = settingsHome + "/finances"
	signInPath   = settingsHome + "/connexion"

	cloudflarePath = "/reseau/cloudflare"
)

func (s *Server) settingsRoutes(mux *http.ServeMux) {
	const p = store.PermSettings
	read := func(path string, h http.HandlerFunc) { mux.HandleFunc("GET "+path, s.space(p, s.withSettings(h))) }
	form := func(path string, h http.HandlerFunc) { mux.HandleFunc("GET "+path, s.writer(p, s.withSettings(h))) }
	post := func(path string, h http.HandlerFunc) { mux.HandleFunc("POST "+path, s.writer(p, s.withSettings(h))) }

	read(settingsHome, s.settingsOverview)
	post(settingsHome+"/importer", s.settingsImport)

	read(sourcesPath, s.sourceList)
	form(sourcesPath+"/nouveau", s.sourceForm)
	post(sourcesPath+"/nouveau", s.sourceSave)
	form(sourcesPath+"/{name}", s.sourceForm)
	post(sourcesPath+"/{name}", s.sourceSave)
	post(sourcesPath+"/{name}/pause", s.sourcePause)
	post(sourcesPath+"/{name}/retirer", s.sourceRemove)

	read(tasksPath, s.taskList)
	post(tasksPath, s.tasksSave)
	post(tasksPath+"/conseil", s.tasksRecommended)
	post(tasksPath+"/fichier", s.tasksReset)
	post(tasksPath+"/{name}/lancer", s.taskRun)
	read(tasksPath+"/{name}/rapport", s.taskReport)

	read(alertsPath, s.alertList)
	post(alertsPath, s.alertRepeat)
	form(alertsPath+"/nouveau", s.channelForm)
	post(alertsPath+"/nouveau", s.channelSave)
	form(alertsPath+"/{name}", s.channelForm)
	post(alertsPath+"/{name}", s.channelSave)
	post(alertsPath+"/{name}/retirer", s.channelRemove)

	post(limitsPath, s.usageLimitsSave)
	post(limitsPath+"/{ref}", s.ownLimitsSave)
	post(limitsPath+"/{ref}/retirer", s.ownLimitsRemove)
	post(playersPath, s.playersSave)

	read(financePath, s.financeSettings)
	post(financePath, s.financeSettingsSave)
	post(financePath+"/fichier", s.financeSettingsReset)

	read(signInPath, s.signInSettings)
	post(signInPath, s.signInSaveURL)
	post(signInPath+"/fournisseurs", s.signInAdd)
	post(signInPath+"/fournisseurs/{id}/retirer", s.signInRemove)

	read(menuPath, s.menuSettings)
	post(menuPath, s.menuSave)
	post(menuPath+"/origine", s.menuReset)

	read(assistantSettings, s.assistantSettingsPage)
	post(assistantSettings, s.assistantSettingsSave)
	read(assistantUsage, s.assistantUsagePage)
	post(assistantSettings+"/desactiver", s.assistantSettingsOff)
}

func (s *Server) withSettings(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Settings == nil {
			s.render(w, r, http.StatusConflict, "error", view{Title: "Configuration", Nav: "settings", Data: errorData{
				Message: "Cette console a été lancée sans configuration : rien ne peut y être réglé.",
			}})
			return
		}
		h(w, r)
	}
}

func (s *Server) settingsView(r *http.Request, title string, data any, crumbs ...crumb) view {
	_, snap, _ := s.loadInventory(r.Context())
	if title != "Configuration" {
		crumbs = append([]crumb{{"Configuration", settingsHome}}, crumbs...)
	}
	return view{Title: title, Nav: "settings", Snapshot: snap, Crumbs: crumbs, Data: data}
}

// settingError is what a form shows. Anything unexpected goes to the log.
func (s *Server) settingError(err error) string {
	var known settings.UserError
	switch {
	case errors.As(err, &known):
		return known.Error()
	case errors.Is(err, store.ErrSettingChanged):
		return "Ce réglage a été changé entre-temps, peut-être par un autre administrateur : recharge la page et recommence."
	case errors.Is(err, store.ErrNotFound):
		return settings.ErrUnknown.Error()
	case strings.Contains(err.Error(), secret.KeyEnv):
		s.Logf("web: réglages: %v", err)
		return "Cairn ne peut pas créer sa clé de chiffrement sur cette machine : ajoute la variable CAIRN_SECRET_KEY à ses variables d'environnement (32 caractères au hasard au moins), puis relance-le."
	}
	s.Logf("web: réglages: %v", err)
	return "Réglage non enregistré. Le détail est dans le journal du serveur cairn web."
}

// changeSetting audits a change, applies it and goes back to a page.
func (s *Server) changeSetting(w http.ResponseWriter, r *http.Request, act, target, detail, done, back string, collect bool, fn func(ctx context.Context, actor string) error) {
	ctx, cancel := s.detached(r)
	defer cancel()
	actor := viewerOf(r).Name()
	f := &flash{Tone: "ok", Title: done}
	if err := s.audited(ctx, actor, act, target, detail, func() error { return fn(ctx, actor) }); err != nil {
		f = &flash{Tone: "error", Title: s.settingError(err)}
	} else if collect {
		s.collectAfter(ctx, actor, f)
	}
	s.notify(r, f)
	http.Redirect(w, r, back, http.StatusSeeOther)
}

func formVersion(r *http.Request) int {
	n, _ := strconv.Atoi(r.PostFormValue("version"))
	return n
}

var originLabels = map[settings.Origin]string{settings.File: "Fichier", settings.Console: "Console", settings.Default: "Par défaut"}

// --- overview -----------------------------------------------------------------

type settingsStep struct {
	Label, State, Tone, URL, Icon string
}

type settingsData struct {
	Steps    []settingsStep
	Files    []string // what still comes from the files
	OnlyFile []string // "dir" sources: only cairn.json can declare them
	Problems []string
	Issues   []configIssue
}

func (s *Server) settingsOverview(w http.ResponseWriter, r *http.Request) {
	st := s.Settings.State()
	d := settingsData{}
	active, broken := len(s.linkedCloudflare(r.Context())), 0
	for _, src := range st.Sources {
		if src.Err != nil {
			broken++
		} else if !src.Paused {
			active++
		}
		if src.Type == "dir" && src.Origin == settings.File {
			d.OnlyFile = append(d.OnlyFile, src.Name)
		}
	}
	sys := settingsStep{Label: "Systèmes", URL: sourcesPath, Icon: "plug", Tone: "ok", State: fmt.Sprintf("%d branché(s)", active)}
	switch {
	case broken > 0:
		sys.Tone, sys.State = "bad", fmt.Sprintf("%d à corriger", broken)
	case active == 0:
		sys.Tone, sys.State = "muted", "Aucun branché. Cairn marche aussi sans : comptabilité, page de statut, équipe."
	}
	read := settingsStep{Label: "Lecture automatique", URL: tasksPath, Icon: "refresh", Tone: "warn", State: "Arrêtée : les pages ne se mettent pas à jour seules"}
	if every := s.refreshEvery(); every > 0 {
		read.Tone, read.State = "ok", fmt.Sprintf("Toutes les %s", humanDuration(every))
	} else if st.Tasks.SavesInventory() {
		read.Tone, read.State = "ok", "Planifiée"
	}
	enabled := len(st.Tasks.EnabledTasks())
	auto := settingsStep{Label: "Tâches automatiques", URL: tasksPath, Icon: "clock", Tone: "ok", State: fmt.Sprintf("%d activée(s) sur %d", enabled, len(taskInfos))}
	if o := st.Tasks.Overdue; o != nil && !o.Disabled {
		if o.Mode == tasks.ModeApply {
			auto.State += ", suspension des impayés réelle"
		} else {
			auto.State += ", suspension des impayés en simulation"
		}
	}
	al := settingsStep{Label: "Alertes", URL: alertsPath, Icon: "megaphone", Tone: "ok", State: fmt.Sprintf("%d canal(aux)", len(st.AlertConfig().Channels))}
	if len(st.AlertConfig().Channels) == 0 {
		al.Tone, al.State = "muted", "Aucun canal : Cairn ne te prévient de rien"
	}
	fin := settingsStep{Label: "Finances", URL: financePath, Icon: "chart", Tone: "ok", State: "Réglées"}
	if f, err := s.settings(); err != nil {
		fin.Tone, fin.State = "bad", "À corriger"
	} else if f == nil {
		fin.Tone, fin.State = "muted", "À remplir pour voir ta rentabilité"
	}
	team := settingsStep{Label: "Connexion de l'équipe", URL: signInPath, Icon: "key", Tone: "muted", State: "Par mot de passe"}
	if n := len(st.SignIn.Providers); n > 0 {
		team.Tone, team.State = "ok", fmt.Sprintf("Par mot de passe ou %d fournisseur(s) externe(s)", n)
	}
	d.Steps = []settingsStep{sys, read, auto, al, fin, team, s.assistantStep()}
	if s.SelfBackup != nil {
		d.Steps = append(d.Steps, s.selfBackupStep())
	}
	for _, k := range s.Settings.Importable() {
		d.Files = append(d.Files, settingLabel(k))
	}
	for range st.Problems {
		d.Problems = append(d.Problems, "Un réglage enregistré est illisible : enregistre-le à nouveau.")
	}
	inv, _, _ := s.loadInventory(r.Context())
	var err error
	if d.Issues, err = s.configIssues(r.Context(), viewerOf(r), st, inv); err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "settings", s.settingsView(r, "Configuration", d))
}

func settingLabel(key string) string {
	switch key {
	case settings.KeyAlerts:
		return "Rappel des alertes"
	case settings.KeyTasks:
		return "Tâches automatiques"
	case settings.KeyFinance:
		return "Finances"
	}
	kind, name, _ := strings.Cut(key, ":")
	if kind == "channel" {
		return "Alerte " + name
	}
	return "Système " + name
}

// settingsImport copies everything the files still decide. One failure does
// not stop the others.
func (s *Server) settingsImport(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.detached(r)
	defer cancel()
	actor := viewerOf(r).Name()
	f := &flash{Tone: "ok"}
	n := 0
	for _, key := range s.Settings.Importable() {
		err := s.audited(ctx, actor, "settings.import", "setting:"+key, "", func() error { return s.Settings.Import(ctx, key, actor) })
		if err != nil {
			f.Tone = "warn"
			f.Lines = append(f.Lines, fmt.Sprintf("%s : non repris", settingLabel(key)), s.settingError(err))
			continue
		}
		n++
	}
	f.Title = fmt.Sprintf("%d réglage(s) repris dans la console.", n)
	if o := s.Settings.State().Tasks.Overdue; o != nil && !o.Disabled && o.Mode == tasks.ModeApply {
		f.Tone = "warn"
		f.Lines = append(f.Lines, "La suspension des impayés était déjà réelle dans tasks.json : elle le reste. Vérifie-la dans Tâches automatiques.")
	}
	s.notify(r, f)
	http.Redirect(w, r, settingsHome, http.StatusSeeOther)
}

// --- systems ------------------------------------------------------------------

// sourceInfo describes a type of system in plain words.
type sourceInfo struct {
	Type, Label, Group string
	Adds               string // what it brings to the console
	Example            string // address
	Secret, Help       string
	Identifier         string // label of the second value, "" when there is none
	Fields             []string
	Optional           bool   // the sign-in may be left empty
	IdentifierOptional bool   // only the second value may
	Page               string // where it is connected, when it has its own page
}

func (i sourceInfo) Has(field string) bool { return slices.Contains(i.Fields, field) }

const (
	groupBilling = "Facturation"
	groupPanel   = "Panels et machines"
	groupNetwork = "Réseau"
	groupSupport = "Support"
	groupBackup  = "Sauvegardes"
	groupLogs    = "Logs"
	groupMetrics = "Mesures"
)

// groupSlugs name the groups in the address of the "add" buttons.
var groupSlugs = map[string]string{"facturation": groupBilling, "machines": groupPanel, "sauvegardes": groupBackup, "logs": groupLogs, "mesures": groupMetrics}

var sourceInfos = []sourceInfo{
	{Type: "clientxcms", Label: "ClientXCMS", Group: groupBilling, Adds: "Tes clients, leurs services, les échéances et les paiements.",
		Example: "https://clients.example.com", Secret: "Clé d'API",
		Help: "Droits à cocher : customers:index, services:index et invoices:index pour lire. Ajoute services:suspend et services:unsuspend pour suspendre depuis Cairn, tickets:index et tickets:show pour voir les tickets."},
	{Type: "whmcs", Label: "WHMCS", Group: groupBilling, Adds: "Tes clients, leurs services, les échéances et les paiements.",
		Example: "https://whmcs.example.com", Identifier: "Identifiant d'API", Secret: "Secret d'API", Fields: []string{"panel"},
		Help: "Rôle d'API à créer avec GetClients, GetClientsProducts, GetInvoices et GetInvoice. Ajoute ModuleSuspend et ModuleUnsuspend pour suspendre depuis Cairn."},
	{Type: "paymenter", Label: "Paymenter", Group: groupBilling, Adds: "Tes clients, leurs services et les échéances. Les paiements restent dans Paymenter.",
		Example: "https://clients.example.com", Secret: "Clé d'API", Fields: []string{"panel"},
		Help: "Clé d'API d'administration, avec View Users, View Services et View Products. Ajoute Update Services pour suspendre depuis Cairn, View Tickets et View Ticket Messages pour voir les tickets. Pour la suspension automatique, coche « Suspendre aussi directement sur le panel » dans les tâches : par son API, Paymenter ne le fait pas lui-même."},
	{Type: "fossbilling", Label: "FOSSBilling", Group: groupBilling, Adds: "Tes clients, leurs services, les échéances et les paiements.",
		Example: "https://clients.example.com", Secret: "Clé d'API", Fields: []string{"panel"},
		Help: "Clé d'API d'un compte d'équipe, dont le groupe peut voir les clients, les commandes et les factures, et gérer les transactions (FOSSBilling n'a pas de droit pour seulement les lire). Ajoute la gestion des commandes pour suspendre depuis Cairn, et la lecture du support pour voir les tickets. Pour la suspension automatique, coche « Suspendre aussi directement sur le panel » dans les tâches : FOSSBilling ne connaît pas les panels de jeu."},
	{Type: "pterodactyl", Label: "Pterodactyl", Group: groupPanel, Adds: "Les serveurs de tes clients, les machines et la place qu'il y reste.",
		Example: "https://panel.example.com", Secret: "Clé Application", Fields: []string{"ca", "restart"},
		Help: "Clé « Application API » du panel, en lecture sur servers, nodes, allocations et users. Ajoute l'écriture sur servers pour suspendre depuis Cairn."},
	{Type: "pelican", Label: "Pelican", Group: groupPanel, Adds: "Les serveurs de tes clients, les machines et la place qu'il y reste.",
		Example: "https://panel.example.com", Secret: "Clé Application", Fields: []string{"ca", "restart"},
		Help: "Clé « Application API » du panel, en lecture sur servers, nodes, allocations et users. Ajoute l'écriture sur servers pour suspendre depuis Cairn."},
	{Type: "pufferpanel", Label: "PufferPanel", Group: groupPanel, Adds: "Les serveurs de tes clients et tes machines.",
		Example: "https://panel.example.com", Identifier: "Identifiant du client OAuth2", Secret: "Secret du client OAuth2", Fields: []string{"ca"},
		Help: "Dans PufferPanel, avec un compte administrateur : ton compte, puis « Clients OAuth2 », et crée un client. Un compte ordinaire ne verrait que ses propres serveurs. Ce client a tous les droits de son compte. Cairn s'en sert pour lire, et pour redémarrer un serveur quand quelqu'un le confirme. Il ne suspend pas : PufferPanel n'a pas de suspension."},
	{Type: "proxmox", Label: "Proxmox VE", Group: groupPanel, Adds: "Tes machines physiques, leurs VM et leurs conteneurs.",
		Example: "https://192.168.1.10:8006", Secret: "Jeton d'API", Fields: []string{"ca"},
		Help: "Jeton avec le rôle PVEAuditor sur « / », écrit en entier : utilisateur@domaine!nom=secret. Pour redémarrer les VPS de tes clients depuis Cairn, ajoute-lui VM.PowerMgmt sur ces machines."},
	{Type: "cloudflare", Label: "Cloudflare", Group: groupNetwork, Adds: "Tes noms de domaine, leurs adresses et tes tunnels.",
		Secret: "Jeton d'API", Fields: []string{"account"},
		Help: "Trois droits en lecture : Zone, DNS et Cloudflare Tunnel.", Page: cloudflarePath},
	{Type: "ovh", Label: "Domaines OVHcloud", Group: groupNetwork, Adds: "Tes noms de domaine gérés chez OVHcloud, et leurs adresses.",
		Example: "https://api.eu.ovhcloud.com/1.0", Identifier: "Clé d'application (Application Key)", Secret: "Secret d'application (Application Secret)", Fields: []string{"consumer"},
		Help: "Crée les trois clés sur https://api.eu.ovhcloud.com/createToken/ avec le droit GET sur /domain/zone et /domain/zone/*. Pour changer les domaines d'un serveur transféré, ajoute PUT sur /domain/zone/*/record/* et POST sur /domain/zone/*/refresh."},
	{Type: "powerdns", Label: "PowerDNS", Group: groupNetwork, Adds: "Les zones de ton propre serveur DNS, et leurs adresses.",
		Example: "https://dns.example.com", Secret: "Clé d'API (api-key)", Fields: []string{"ca"},
		Help: "Active l'API dans pdns.conf : api=yes, api-key, webserver-address et webserver-allow-from avec l'adresse de Cairn. Ailleurs que sur la machine de Cairn, mets un proxy en https devant. Cette clé peut tout changer : Cairn ne change que la destination d'un domaine, quand tu le confirmes."},
	{Type: "discord", Label: "Discord", Group: groupSupport, Adds: "Les tickets de support ouverts sur ton serveur Discord, quel que soit le bot qui les crée.",
		Secret: "Jeton du bot", Fields: []string{"discord"},
		Help: "Crée une application sur le portail développeur de Discord, active « Message Content Intent » dans la page Bot et copie le jeton. Invite ce bot sur ton serveur, puis donne-lui « Voir les salons » et « Voir les anciens messages » dans les catégories de tickets, et « Gérer les fils » si tes tickets sont des fils privés. Cairn ne fait que lire."},
	{Type: "loki", Label: "Loki", Group: groupLogs, Adds: "La recherche dans les logs de tes machines. Cairn les lit dans Loki au moment de la recherche et n'en garde aucune copie.",
		Example: "http://127.0.0.1:3100", Identifier: "Utilisateur (facultatif)", Secret: "Mot de passe ou jeton (facultatif)", Fields: []string{"loki", "ca"}, Optional: true,
		Help: "Laisse l'utilisateur et le mot de passe vides si Loki est sur la même machine que Cairn. Ailleurs, l'adresse doit être en https, protégée par un mot de passe. Installation pas à pas : docs/LOGS.md."},
	{Type: "prometheus", Label: "Prometheus", Group: groupMetrics, Adds: "Le processeur, la mémoire, les disques, le réseau et les températures des machines que ton Prometheus suit déjà avec node_exporter ou windows_exporter.",
		Example: "http://127.0.0.1:9090", Identifier: "Utilisateur (facultatif)", Secret: "Mot de passe ou jeton (facultatif)", Fields: []string{"tenant", "ca"}, Optional: true,
		Help: "Laisse l'utilisateur et le mot de passe vides si Prometheus est sur la même machine que Cairn. Ailleurs, l'adresse doit être en https, protégée par un mot de passe. Cairn ne fait que lire."},
	{Type: "redfish", Label: "iLO, iDRAC et Redfish", Group: groupMetrics, Adds: "La consommation électrique, la température du processeur et les pannes de tes serveurs physiques : alimentations, ventilateurs, mémoire. Lues dans leur carte de gestion : iLO 4 ou plus, iDRAC, XClarity, Supermicro.",
		Identifier: "Utilisateur", Secret: "Mot de passe", Fields: []string{"devices", "ca"},
		Help: "Crée sur chaque carte un compte en lecture seule, le même partout (sur iLO, le seul droit « Login »). Cairn ne fait que lire."},
	{Type: "ipmi", Label: "IPMI", Group: groupMetrics, Adds: "La consommation électrique, la température du processeur et les pannes d'alimentation, de ventilateur et de disque des serveurs physiques trop anciens pour Redfish.",
		Identifier: "Utilisateur", Secret: "Mot de passe", Fields: []string{"devices"},
		Help: "Un compte de niveau « User » suffit. IPMI laisse n'importe qui sur ce réseau récupérer de quoi deviner un mot de passe faible : choisis-en un long, qui ne sert nulle part ailleurs, et garde ces cartes sur un réseau séparé."},
	{Type: "snmp", Label: "SNMP", Group: groupMetrics, Adds: "Les onduleurs, les prises électriques, les switchs et les NAS : watts, passage sur batterie, trafic, et selon l'appareil processeur, mémoire et disque.",
		Identifier: "Utilisateur SNMP v3 (vide : v2c)", Secret: "Mot de passe v3, ou communauté v2c", Fields: []string{"devices", "snmp"}, IdentifierOptional: true,
		Help: "En lecture seule. SNMP v2c circule en clair : préfère la version 3, signée et chiffrée (SHA et AES)."},
	{Type: "pterodactyl-backups", Label: "Sauvegardes Pterodactyl", Group: groupBackup, Adds: "Les sauvegardes faites par le panel pour chaque serveur.",
		Example: "https://panel.example.com", Secret: "Clé client", Fields: []string{"backup", "ca"},
		Help: "Clé « Client API » d'un compte administrateur du panel."},
	{Type: "pelican-backups", Label: "Sauvegardes Pelican", Group: groupBackup, Adds: "Les sauvegardes faites par le panel pour chaque serveur.",
		Example: "https://panel.example.com", Secret: "Clé client", Fields: []string{"backup", "ca"},
		Help: "Clé « Client API » d'un compte administrateur du panel."},
	{Type: "pufferpanel-backups", Label: "Sauvegardes PufferPanel", Group: groupBackup, Adds: "Les sauvegardes faites par le panel pour chaque serveur.",
		Example: "https://panel.example.com", Identifier: "Identifiant du client OAuth2", Secret: "Secret du client OAuth2", Fields: []string{"backup", "ca"},
		Help: "Le client OAuth2 d'un compte administrateur : celui de la source PufferPanel convient. Cairn ne fait que lire cette liste. Le panel ne donne pas la taille des sauvegardes, et ne garde aucune trace de celles qui ont échoué."},
	{Type: "proxmox-backups", Label: "Sauvegardes Proxmox VE", Group: groupBackup, Adds: "Les sauvegardes vzdump de tes VM et conteneurs.",
		Example: "https://192.168.1.10:8006", Secret: "Jeton d'API", Fields: []string{"backup", "storage", "ca"},
		Help: "Jeton avec les rôles PVEDatastoreUser sur /storage et PVEAuditor sur /vms, écrit en entier : utilisateur@domaine!nom=secret."},
	{Type: "pbs", Label: "Proxmox Backup Server", Group: groupBackup, Adds: "Les sauvegardes de tes VM et conteneurs, et leur vérification.",
		Example: "https://192.168.1.20:8007", Secret: "Jeton d'API", Fields: []string{"backup", "datastore", "ca"},
		Help: "Jeton avec le rôle DatastoreAudit sur /datastore, écrit en entier : utilisateur@domaine!nom:secret."},
	{Type: "s3", Label: "Stockage S3", Group: groupBackup, Adds: "Les fichiers de sauvegarde d'un bucket : Backblaze, Wasabi, R2, OVHcloud, MinIO…",
		Example: "https://s3.fr-par.scw.cloud", Identifier: "Clé d'accès", Secret: "Clé secrète", Fields: []string{"backup", "s3"},
		Help: "Une clé qui peut seulement lister le bucket suffit."},
	{Type: "gdrive", Label: "Google Drive", Group: groupBackup, Adds: "Les fichiers de sauvegarde d'un dossier Google Drive.",
		Secret: "Clé du compte de service (JSON)", Fields: []string{"backup", "gdrive"},
		Help: "Colle le contenu du fichier JSON, puis partage le dossier en lecture avec l'adresse du compte de service."},
	{Type: "dir", Label: "Dossier de cette machine", Group: groupBackup, Adds: "Les fichiers de sauvegarde d'un dossier : partage réseau, SFTP ou disque monté.",
		Fields: []string{"backup", "dir"},
		Help:   "Cairn liste les fichiers de ce dossier sans jamais les ouvrir. La liste des dossiers permis se règle sur la machine, avec la variable CAIRN_BACKUP_DIRS."},
}

func sourceInfoOf(typ string) (sourceInfo, bool) {
	i := slices.IndexFunc(sourceInfos, func(x sourceInfo) bool { return x.Type == typ })
	if i < 0 {
		return sourceInfo{Type: typ, Label: systemLabel(typ), Group: groupBackup}, false
	}
	return sourceInfos[i], true
}

type sourceGroup struct {
	Label string
	Types []sourceInfo
}

type sourceLine struct {
	Name, Label, Address, Origin string
	State, Tone, Detail          string
	URL                          string // where to change it, "" when only cairn.json can
	Paused, Removable, Pausable  bool
	Read                         []string // what the last reading found
}

type sourceListData struct {
	Sources []sourceLine
	Groups  []sourceGroup
	Only    bool   // opened from a page, to connect one kind of system
	Back    string // that page
	Folders bool   // the machine allows at least one folder
}

func (s *Server) sourceList(w http.ResponseWriter, r *http.Request) {
	inv, _, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	stats := map[string]core.SourceStats{}
	for _, x := range core.ComputeStats(inv).Sources {
		stats[x.Source] = x
	}
	failed := map[string]string{}
	for _, e := range inv.Errors {
		failed[e.Source] = e.Err
	}
	d := sourceListData{Groups: sourceGroups(), Back: backParam(r, ""), Folders: len(s.Settings.File.BackupDirs) > 0}
	if only, ok := groupSlugs[r.URL.Query().Get("groupe")]; ok {
		d.Only = true
		d.Groups = slices.DeleteFunc(d.Groups, func(g sourceGroup) bool { return g.Label != only })
	}
	for _, src := range s.Settings.State().Sources {
		info, _ := sourceInfoOf(src.Type)
		l := sourceLine{Name: src.Name, Label: info.Label, Address: addressOf(src.Source), Origin: originLabels[src.Origin], Paused: src.Paused,
			Pausable: true, Removable: src.Origin == settings.Console}
		if src.Type != "dir" || src.Origin == settings.Console {
			l.URL = sourcesPath + "/" + url.PathEscape(src.Name)
		}
		x, read := stats[src.Name]
		switch {
		case src.Err != nil:
			l.State, l.Tone, l.Detail = "À corriger", "bad", s.sourceProblem(src.Err)
		case src.Paused:
			l.State, l.Tone = "En pause", "muted"
		case !read:
			l.State, l.Tone = "Pas encore lu", "muted"
		case !x.OK:
			l.State, l.Tone, l.Detail = "Erreur", "bad", failed[src.Name]
		default:
			l.State, l.Tone, l.Read = "Lu", "ok", foundLines(x)
		}
		d.Sources = append(d.Sources, l)
	}
	// Accounts linked on the network page are systems too.
	for _, name := range s.linkedCloudflare(r.Context()) {
		l := sourceLine{Name: name, Label: "Cloudflare", Origin: originLabels[settings.Console], State: "Pas encore lu", Tone: "muted", URL: cloudflarePath}
		if x, read := stats[name]; read && x.OK {
			l.State, l.Tone, l.Read = "Lu", "ok", foundLines(x)
		} else if read {
			l.State, l.Tone, l.Detail = "Erreur", "bad", failed[name]
		}
		d.Sources = append(d.Sources, l)
	}
	s.render(w, r, http.StatusOK, "settings_sources", s.settingsView(r, "Systèmes", d))
}

func (s *Server) linkedCloudflare(ctx context.Context) []string {
	ns, ok := s.networkStore()
	if !ok {
		return nil
	}
	list, err := ns.CloudflareAccounts(ctx)
	if err != nil {
		s.Logf("web: cloudflare: %v", err)
	}
	var out []string
	for _, a := range list {
		out = append(out, a.Name)
	}
	return out
}

func (s *Server) sourceProblem(err error) string {
	var known settings.UserError
	if errors.As(err, &known) {
		return known.Error()
	}
	return "Ce réglage est incomplet : ouvre-le et enregistre-le à nouveau."
}

func sourceGroups() []sourceGroup {
	var out []sourceGroup
	for _, g := range []string{groupBilling, groupPanel, groupNetwork, groupSupport, groupMetrics, groupLogs, groupBackup} {
		sg := sourceGroup{Label: g}
		for _, i := range sourceInfos {
			if i.Group == g {
				sg.Types = append(sg.Types, i)
			}
		}
		out = append(out, sg)
	}
	return out
}

type sourceFormData struct {
	Info      sourceInfo
	In        config.Source // never holds a secret
	CA        string
	New       bool
	HasSecret bool
	HasClient bool // the optional key that restarts servers is stored
	FromFile  bool // it applies from cairn.json for now
	Version   int
	Links     []string
	Folders   []string // of this machine, allowed by who runs Cairn
	Back      string   // the page that asked for this system
	Error     string
	Force     bool // offer to save although the test failed
	Action    string
}

func (s *Server) sourceFormData(r *http.Request) (sourceFormData, bool) {
	name := r.PathValue("name")
	st := s.Settings.State()
	d := sourceFormData{New: name == "", Action: r.URL.Path, Folders: s.Settings.File.BackupDirs, Back: backParam(r, "")}
	for _, x := range st.Sources {
		if x.Name != name && !config.IsBackup(x.Type) {
			d.Links = append(d.Links, x.Name)
		}
	}
	if d.New {
		info, ok := sourceInfoOf(r.FormValue("type"))
		if !ok || info.Type == "dir" && len(d.Folders) == 0 {
			return d, false
		}
		d.Info, d.In.Type = info, info.Type
		if _, taken := st.Source(info.Type); !taken && r.Method == http.MethodGet {
			d.In.Name = info.Type
		}
		return d, true
	}
	src, ok := st.Source(name)
	if !ok || src.Type == "dir" && src.Origin == settings.File {
		return d, false
	}
	info, ok := sourceInfoOf(src.Type)
	if !ok {
		return d, false
	}
	d.Info, d.In, d.CA, d.Version = info, src.Source, src.CAText(), src.Meta.Version
	d.HasSecret, d.HasClient, d.FromFile = src.Token != "", src.ClientToken != "", src.Origin == settings.File
	d.In.Token, d.In.Identifier, d.In.ClientToken = "", "", ""
	return d, true
}

func (s *Server) renderSourceForm(w http.ResponseWriter, r *http.Request, status int, d sourceFormData) {
	d.In.Token, d.In.Identifier, d.In.ClientToken = "", "", ""
	title := "Brancher " + d.Info.Label
	if !d.New {
		title = "Régler " + d.In.Name
	}
	s.render(w, r, status, "settings_source", s.settingsView(r, title, d, crumb{"Systèmes", sourcesPath}))
}

func (s *Server) sourceForm(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("name") == "" && r.FormValue("type") == "" {
		http.Redirect(w, r, sourcesPath, http.StatusSeeOther)
		return
	}
	d, ok := s.sourceFormData(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if d.New && d.Info.Page != "" {
		http.Redirect(w, r, d.Info.Page, http.StatusSeeOther)
		return
	}
	s.renderSourceForm(w, r, http.StatusOK, d)
}

const testTimeout = 45 * time.Second

func (s *Server) sourceSave(w http.ResponseWriter, r *http.Request) {
	d, ok := s.sourceFormData(r)
	if !ok {
		if r.PathValue("name") == "" {
			s.settingsRefused(w, r, "Choisis d'abord le type de système à brancher.", sourcesPath)
			return
		}
		s.notFound(w, r)
		return
	}
	v := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
	d.Version = formVersion(r)
	if d.New {
		d.In.Name = v("name")
	}
	stored := addressOf(d.In)
	d.In.URL, d.CA = v("url"), v("ca")
	d.In.PanelType, d.In.Account = v("panel_type"), v("account")
	d.In.Bucket, d.In.Prefix, d.In.Region, d.In.Addressing = v("bucket"), v("prefix"), v("region"), v("addressing")
	d.In.Folder, d.In.Drive, d.In.Datastore, d.In.Storage = v("folder"), v("drive"), v("datastore"), v("storage")
	d.In.Guild, d.In.Channels = v("guild"), v("channels")
	d.In.Tenant, d.In.HostLabel, d.In.ServiceLabel = v("tenant"), v("host_label"), v("service_label")
	d.In.Hosts = nil
	for line := range strings.Lines(v("hosts")) {
		if line = strings.Join(strings.Fields(line), " "); line != "" {
			d.In.Hosts = append(d.In.Hosts, line)
		}
	}
	d.In.Link, d.In.MaxAgeRaw, d.In.Path = v("link"), v("max_age"), v("path")
	in := d.In
	in.CAPEM, in.Token, in.Identifier = d.CA, r.PostFormValue("token"), r.PostFormValue("identifier")
	in.ClientToken = r.PostFormValue("client_token")

	ctx, cancel := s.detached(r)
	defer cancel()
	refuse := func(msg string) {
		d.Error = msg
		s.renderSourceForm(w, r, http.StatusUnprocessableEntity, d)
	}
	src, err := s.Settings.PrepareSource(ctx, in, d.New)
	if err != nil {
		refuse(s.settingError(err))
		return
	}
	forget := src.CanRestart() && src.ClientToken != "" && v("client_forget") != "" && v("client_token") == ""
	if forget {
		src.ClientToken = ""
	}
	actor := viewerOf(r).Name()
	if !s.testLimiter.allow(actor, s.Now()) {
		refuse("Trop de tests à la suite : attends une minute.")
		return
	}

	// Every test is audited: it makes Cairn call an address.
	target := settings.SourceKey(src.Name)
	var stats core.SourceStats
	var notes []string
	var shown error
	err = s.audited(ctx, actor, "settings.test", target, src.Type+" "+addressOf(src), func() error {
		c, stop := context.WithTimeout(ctx, testTimeout)
		defer stop()
		var raw error
		stats, notes, shown, raw = s.Settings.ReadSource(c, src)
		if raw != nil {
			s.Logf("web: test de %s : %v", target, raw)
		}
		return shown
	})
	if err != nil && shown == nil {
		s.fail(w, r, err) // the audit log
		return
	}
	only := r.PostFormValue("do") == "test"
	if shown != nil && (only || r.PostFormValue("force") == "") {
		d.Force = !only
		refuse(shown.Error())
		return
	}
	f := &flash{Tone: "ok", Title: "Connexion réussie."}
	if shown != nil {
		f = &flash{Tone: "warn", Title: "Enregistré, mais la connexion ne marche pas encore.", Lines: []string{shown.Error()}}
	} else {
		f.Lines = append(foundLines(stats), notes...)
	}
	if only {
		s.notify(r, f)
		http.Redirect(w, r, d.Action, http.StatusSeeOther)
		return
	}
	detail := src.Type + " " + addressOf(src)
	if strings.TrimSpace(in.Token) != "" {
		detail += ", secret remplacé"
	}
	if forget {
		detail += ", clé client retirée"
	} else if v("client_token") != "" && src.ClientToken != "" {
		detail += ", clé client remplacée"
	}
	if !d.New && stored != addressOf(src) {
		detail += ", avant : " + stored
	}
	if err := s.audited(ctx, actor, "settings.source", target, detail, func() error {
		return s.Settings.SaveSource(ctx, src, d.Version, actor)
	}); err != nil {
		refuse(s.settingError(err))
		return
	}
	if shown == nil {
		f.Title = "Connexion réussie, système enregistré."
	}
	s.collectAfter(ctx, actor, f)
	s.notify(r, f)
	http.Redirect(w, r, backParam(r, sourcesPath), http.StatusSeeOther)
}

// addressOf is where a source is, in one line.
func addressOf(s config.Source) string {
	if !s.HasDevices() {
		return s.URL
	}
	const shown = 5
	var out []string
	for _, h := range s.Hosts[:min(len(s.Hosts), shown)] {
		host, _, _ := strings.Cut(h, " ")
		out = append(out, host)
	}
	if more := len(s.Hosts) - shown; more > 0 {
		out = append(out, fmt.Sprintf("+ %d", more))
	}
	return strings.Join(out, ", ")
}

// foundLines tells what a test could read.
func foundLines(x core.SourceStats) []string {
	var out []string
	add := func(n int, text string) {
		if n > 0 {
			out = append(out, fmt.Sprintf(text, n))
		}
	}
	add(x.Customers, "%d client(s) lu(s)")
	add(x.Services, "%d service(s) lu(s)")
	add(x.Servers, "%d serveur(s) lu(s)")
	add(x.Nodes, "%d machine(s) lue(s)")
	add(x.VMs+x.Containers, "%d VM et conteneur(s) lu(s)")
	add(x.Zones, "%d domaine(s) lu(s)")
	add(x.Tunnels, "%d tunnel(s) lu(s)")
	add(x.Backups, "%d sauvegarde(s) lue(s)")
	add(x.Tickets, "%d ticket(s) ouvert(s)")
	if len(out) == 0 && x.System == "prometheus" {
		return []string{"Prometheus répond : les mesures arrivent dans Mes machines › Performances sous cinq minutes."}
	}
	if (&config.Source{Type: x.System}).HasDevices() && len(out) == 0 {
		return []string{"Les appareils répondent : les mesures arrivent dans Mes machines › Performances sous cinq minutes."}
	}
	if len(out) == 0 && x.System == "loki" {
		return []string{"Loki répond : la recherche est prête dans Mes machines › Logs."}
	}
	if len(out) == 0 {
		out = []string{"Le système répond, mais il est encore vide."}
	}
	return out
}

func (s *Server) settingsRefused(w http.ResponseWriter, r *http.Request, msg, back string) {
	s.notify(r, &flash{Tone: "error", Title: msg})
	http.Redirect(w, r, back, http.StatusSeeOther)
}

func (s *Server) sourcePause(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if _, ok := s.Settings.State().Source(name); !ok {
		s.notFound(w, r)
		return
	}
	pause := r.PostFormValue("on") != ""
	act, done := "settings.resume", "Lecture reprise."
	if pause {
		act, done = "settings.pause", "Système en pause : Cairn ne le lit plus et n'agit plus dessus."
	}
	s.changeSetting(w, r, act, settings.SourceKey(name), "", done, sourcesPath, true, func(ctx context.Context, actor string) error {
		return s.Settings.PauseSource(ctx, name, pause, actor)
	})
}

func (s *Server) sourceRemove(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	src, ok := s.Settings.State().Source(name)
	if !ok || src.Origin != settings.Console {
		s.notFound(w, r)
		return
	}
	done := "Système retiré, son secret est effacé de Cairn."
	if src.InFile {
		done = "Réglage de la console retiré : cairn.json s'applique à nouveau."
	}
	s.changeSetting(w, r, "settings.remove", settings.SourceKey(name), "", done, sourcesPath, true, func(ctx context.Context, _ string) error {
		return s.Settings.Remove(ctx, settings.SourceKey(name))
	})
}

// --- pages without their system -------------------------------------------------

func kindsOf(inv *core.Inventory) map[core.Kind]bool {
	out := map[core.Kind]bool{}
	for _, s := range inv.Sources {
		out[s.Kind] = true
	}
	return out
}

// pageNeeds: which systems fill a page, and what they would add to it.
var pageNeeds = map[string]struct {
	Kinds []core.Kind
	Text  string
}{
	"customers":      {[]core.Kind{core.KindBilling, core.KindManual}, "Ajoute tes clients à la main, ou branche ClientXCMS ou WHMCS pour les voir arriver seuls."},
	"services":       {[]core.Kind{core.KindBilling, core.KindManual}, "Ajoute tes services à la main, ou branche ClientXCMS ou WHMCS pour les voir arriver seuls."},
	"growth":         {[]core.Kind{core.KindBilling, core.KindManual}, "Branche ClientXCMS ou WHMCS, ou ajoute tes clients à la main : Cairn les comptera chaque mois."},
	"debtors":        {[]core.Kind{core.KindBilling}, "Tu peux noter toi-même un paiement attendu. Branche ClientXCMS ou WHMCS pour que les factures en retard arrivent seules."},
	"ledger":         {[]core.Kind{core.KindBilling}, "Tu peux inscrire toi-même recettes et achats. Branche ClientXCMS ou WHMCS pour que les paiements arrivent seuls."},
	"servers":        {[]core.Kind{core.KindPanel}, "Branche Pterodactyl ou Pelican pour voir ici les serveurs de tes clients."},
	"infrastructure": {[]core.Kind{core.KindPanel, core.KindHypervisor, core.KindManual}, "Ajoute tes machines à la main, ou branche Pterodactyl, Pelican ou Proxmox VE pour voir aussi leur occupation."},
	"performance":    {[]core.Kind{core.KindHypervisor, core.KindPanel, core.KindManual, core.KindMetrics}, "Branche Proxmox VE, Prometheus, une carte iLO, un appareil SNMP ou un panel avec sa clé client, ou installe l'agent de Cairn sur une machine, pour suivre ici le processeur, la mémoire, le disque et le réseau de tes machines."},
	"agents":         {[]core.Kind{core.KindHypervisor, core.KindPanel, core.KindManual}, "Ajoute d'abord tes machines à la main, ou branche Proxmox VE ou un panel : tu choisiras ensuite celles qui reçoivent un agent."},
	"netguard":       {[]core.Kind{core.KindPanel}, "Branche Pterodactyl ou Pelican pour choisir ici quels serveurs d'un client peuvent se joindre."},
	"capacity":       {[]core.Kind{core.KindPanel}, "Branche Pterodactyl ou Pelican pour savoir ici combien tu peux encore vendre sur chaque machine."},
	"backups":        {[]core.Kind{core.KindBackup}, "Branche Proxmox Backup Server, un stockage S3 ou Google Drive pour vérifier ici que tout est sauvegardé."},
	"network":        {[]core.Kind{core.KindNetwork}, "Branche Cloudflare, OVHcloud ou PowerDNS pour voir ici tes domaines et leurs adresses."},
	"logs":           {[]core.Kind{core.KindLogs}, "Branche Loki, l'outil libre qui rassemble les logs de tes machines, pour chercher dedans ici."},
	"anomalies":      {[]core.Kind{core.KindBilling, core.KindPanel, core.KindHypervisor, core.KindNetwork, core.KindBackup}, "Branche ta facturation et ton panel : Cairn les compare et montre ici ce qui ne colle pas."},
	"status":         {[]core.Kind{core.KindBilling, core.KindPanel, core.KindHypervisor, core.KindNetwork}, "Tu peux publier la page et tes annonces dès maintenant. Branche un système pour que son état soit mesuré tout seul."},
}

// needs is the text of a page none of whose systems is connected.
func (s *Server) needs(nav string, read map[core.Kind]bool) string {
	n, ok := pageNeeds[nav]
	if !ok {
		return ""
	}
	have := func(k core.Kind) bool { return read[k] }
	if slices.ContainsFunc(n.Kinds, have) {
		return ""
	}
	if s.Settings != nil && slices.ContainsFunc(s.Settings.State().Sources, func(x settings.Source) bool { return slices.Contains(n.Kinds, settings.KindOf(x.Type)) }) {
		return "" // connected, not read yet
	}
	return n.Text
}
