package extension

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/store"
)

// Permissions an extension may ask for. The list is closed: administration,
// accounts, tokens and secrets have no permission, so nothing can grant
// them. Nor does reading the accounting: PermInvoices only adds to it. None acts on the connected systems either: PermPropose
// only asks a person to; PermRestart, PermVault, PermRecords and PermSuspend let
// Cairn act on what the extension brings itself.
const (
	PermInfra      = "inventory:infra"
	PermCustomers  = "inventory:customers"
	PermNetwork    = "inventory:network"
	PermSources    = "sources:read"
	PermIssues     = "issues:read"
	PermTransfers  = "transfers:read"
	PermEvents     = "events:subscribe"
	PermAlerts     = "alerts:publish"
	PermTasks      = "tasks:schedule"
	PermPage       = "ui:page"
	PermWidget     = "ui:widget"
	PermForm       = "ui:form"
	PermAPI        = "api:serve"
	PermPortal     = "portal:page"
	PermEntries    = "portal:form"
	PermNotify     = "portal:notify"
	PermRequests   = "portal:requests"
	PermPropose    = "actions:propose"
	PermProbe      = "servers:probe"
	PermServerLink = "servers:link"
	PermPrivate    = "portal:private-addresses"
	PermWebhook    = "webhooks:receive"
	PermProvide    = "inventory:provide"
	PermBackups    = "inventory:provide-backups"
	PermDomains    = "inventory:provide-domains"
	PermBilling    = "inventory:provide-billing"
	PermLink       = "inventory:link"
	PermUsage      = "inventory:provide-usage"
	PermRestart    = "servers:restart"
	PermVault      = "servers:backups"
	PermFiles      = "servers:files"
	PermRecords    = "domains:write"
	PermSuspend    = "services:suspend"
	PermInvoices   = "payments:provide"
	PermPublish    = "events:publish"
	PermJobs       = "jobs:run"
	PermCommand    = "cli:command"

	netPrefix = "network:" // network:api.example.com
)

// PermInfo explains a permission to the administrator who approves it.
type PermInfo struct {
	ID        string
	Label     string
	Sensitive bool // personal data, data leaving Cairn, or a say in what changes
}

var permInfos = []PermInfo{
	{PermInfra, "Voir les serveurs, les machines et les sauvegardes, sans les adresses e-mail", false},
	{PermCustomers, "Voir les clients et leurs services, avec leurs noms et adresses e-mail", true},
	{PermNetwork, "Voir les noms de domaine et les tunnels", false},
	{PermProvide, "Ajouter à l'inventaire les serveurs et les machines d'un autre système. Toi seul les relies à un client", true},
	{PermBackups, "Ajouter les sauvegardes d'un autre système. Cairn s'y fie pour dire si un serveur est bien sauvegardé, et les montre à son client", true},
	{PermDomains, "Ajouter les noms de domaine d'un autre fournisseur. Cairn les relie aux services comme ceux de Cloudflare, et les montre à leur client", true},
	{PermRecords, "Changer où mènent les noms de domaine qu'elle ajoute, quand ton équipe le choisit après un transfert", true},
	{PermBilling, "Ajouter les clients et les services d'un autre logiciel de facturation, et les relier aux serveurs qu'elle ajoute elle-même", true},
	{PermLink, "Relier elle-même ses services aux serveurs de tes panels. Le client d'un service voit alors le serveur et peut s'en servir dans l'espace client", true},
	{PermSuspend, "Suspendre et réactiver les services qu'elle ajoute, quand ton équipe le demande dans Cairn. Le serveur relié est suspendu aussi", true},
	{PermInvoices, "Donner les factures et les paiements de ce logiciel. Chaque paiement s'inscrit dans ton livre des recettes, d'où rien ne s'efface. Elle ne lit pas ta comptabilité", true},
	{PermUsage, "Mesurer les serveurs et les machines qu'elle ajoute. Leurs clients peuvent voir ces mesures", false},
	{PermRestart, "Redémarrer les serveurs qu'elle ajoute, quand ton équipe ou leur client le demande dans Cairn", true},
	{PermVault, "Créer, restaurer et donner à télécharger les sauvegardes des serveurs qu'elle ajoute, quand leur client le demande dans Cairn", true},
	{PermFiles, "Lire les fichiers des serveurs qu'elle ajoute, et y écrire ceux d'un autre serveur, quand ton équipe lance une copie, un import ou un export", true},
	{PermSources, "Voir l'état des systèmes connectés, sans leurs jetons", false},
	{PermIssues, "Voir les anomalies", false},
	{PermTransfers, "Voir où en sont les transferts de serveurs et les demandes des clients, sans adresse, clé ni message d'erreur", false},
	{PermEvents, "Être prévenue de ce qui change, dans les domaines qu'elle peut voir", false},
	{PermPublish, "Prévenir d'autres extensions. Seules celles qui peuvent lire au moins les mêmes choses qu'elle reçoivent ses messages", false},
	{PermWebhook, "Recevoir des messages d'autres logiciels, à une adresse secrète que tu crées", true},
	{PermAlerts, "Envoyer des alertes sur les canaux de Cairn", false},
	{PermTasks, "Travailler à intervalle régulier", false},
	{PermJobs, "Lancer des travaux longs en arrière-plan, un à la fois. Ils se suivent et s'arrêtent dans Opérations", false},
	{PermCommand, "Ajouter des commandes à cairn, pour qui a accès au serveur de Cairn", false},
	{PermPage, "Afficher une page dans la console", false},
	{PermWidget, "Afficher un bloc sur le tableau de bord", false},
	{PermForm, "Mettre des formulaires dans ses pages, et recevoir ce que ton équipe y écrit", true},
	{PermAPI, "Répondre à d'autres logiciels par l'API de Cairn, avec un jeton qui a les mêmes droits de lecture", false},
	{PermPortal, "Afficher une page à tes clients, dans l'espace client. Elle est préparée à part pour chacun, avec ses seuls services", true},
	{PermEntries, "Recevoir ce que tes clients envoient depuis cette page, et le garder", true},
	{PermNotify, "Écrire à tes clients dans « Mes notifications ». Ils le reçoivent aussi par e-mail ou sur leur téléphone, selon leurs choix", true},
	{PermRequests, "Placer dans sa page le formulaire de Cairn où un client donne l'accès à son ancien serveur, pour une copie. Elle ne voit pas ce qu'il y écrit", true},
	{PermPrivate, "Voir les adresses privées du serveur d'un client pour les montrer sur sa page, dans les seules plages que tu choisis ensuite", true},
	{PermProbe, "Demander à Cairn si un serveur de tes panels répond aux joueurs, sur un de ses ports. Un client ne peut tester que le sien", false},
	{PermServerLink, "Permettre à deux serveurs d'un même client de se joindre par le réseau interne de leur node. Cairn vérifie à chaque fois qu'ils sont au même client", true},
	{PermPropose, "Te proposer de suspendre ou réactiver un service, ou de redémarrer un serveur, parmi ce qu'elle peut voir. Rien ne se fait sans l'accord d'une personne", true},
}

// consolePerms: what an account must hold to look at the page of an
// extension that reads an area. Without it, the page would leak the area.
var consolePerms = map[string]string{
	PermInfra: store.PermInfra, PermCustomers: store.PermCustomers, PermNetwork: store.PermNetwork,
	PermSources: store.PermSources, PermIssues: store.PermIssues, PermTransfers: store.PermInfra,
}

// ConsolePerms lists the console permissions needed to see what an
// extension displays.
func ConsolePerms(granted []string) []string {
	var out []string
	for _, p := range granted {
		if c := consolePerms[p]; c != "" {
			out = append(out, c)
		}
	}
	return out
}

var hostRE = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)

// CheckPermission refuses what is not in the list.
func CheckPermission(p string) error {
	if host, ok := strings.CutPrefix(p, netPrefix); ok {
		if _, err := netip.ParseAddr(host); err == nil || len(host) > 253 || !hostRE.MatchString(host) {
			return fmt.Errorf("permission %q : attendu un nom de domaine public en minuscules, sans port ni joker", p)
		}
		return nil
	}
	if slices.ContainsFunc(permInfos, func(i PermInfo) bool { return i.ID == p }) {
		return nil
	}
	return fmt.Errorf("permission %q inconnue : une extension ne peut pas la recevoir", p)
}

// DescribePermission returns the sentence shown before approval.
func DescribePermission(p string) PermInfo {
	if host, ok := strings.CutPrefix(p, netPrefix); ok {
		return PermInfo{p, "Échanger des données avec " + host + ", hors de Cairn", true}
	}
	for _, i := range permInfos {
		if i.ID == p {
			return i
		}
	}
	return PermInfo{ID: p, Label: p, Sensitive: true}
}

// Missing lists the permissions of want that are not in have.
func Missing(want, have []string) []string {
	var out []string
	for _, p := range want {
		if !slices.Contains(have, p) {
			out = append(out, p)
		}
	}
	return out
}
