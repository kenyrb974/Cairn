package web

import (
	"context"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/automate"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/store"
)

// The audit log keeps codes: they never change, and the API gives them. The
// pages say them in words.

// auditLabels names the actions of the audit log. An action without a name
// shows its code; TestAuditActionsHaveNames finds the missing ones.
var auditLabels = map[string]string{
	"suspend":   "Suspendre un service",
	"unsuspend": "Réactiver un service",
	"restart":   "Redémarrer un serveur",

	"backup.create":   "Créer une sauvegarde",
	"backup.restore":  "Restaurer une sauvegarde",
	"backup.download": "Télécharger une sauvegarde",
	"backup.delete":   "Supprimer une sauvegarde",
	"backup.lock":     "Protéger une sauvegarde",
	"backup.unlock":   "Ne plus protéger une sauvegarde",

	"agent.create":  "Créer le jeton d'un agent",
	"agent.revoke":  "Révoquer un agent",
	"assistant.ask": "Interroger l'assistant",

	"automation.create": "Créer une automatisation",
	"automation.change": "Modifier une automatisation",
	"automation.pause":  "Mettre une automatisation en pause",
	"automation.resume": "Reprendre une automatisation",
	"automation.remove": "Retirer une automatisation",
	"automation.stop":   "Arrêter la suite d'une automatisation",

	"bank.import":  "Importer un relevé bancaire",
	"bank.forget":  "Retirer un relevé bancaire",
	"bank.ignore":  "Ignorer une opération bancaire",
	"bank.restore": "Remettre une opération bancaire à traiter",

	"bill.add":    "Ajouter une facture à payer",
	"bill.pay":    "Payer une échéance",
	"bill.skip":   "Classer une échéance sans paiement",
	"bill.reopen": "Remettre une échéance dans la liste",
	"bill.close":  "Arrêter une échéance",

	"client.login":            "Connexion d'un client",
	"client.join":             "Premier accès d'un client",
	"client.invite":           "Inviter un collaborateur",
	"client.uninvite":         "Annuler l'invitation d'un collaborateur",
	"client.revoke":           "Retirer l'accès d'un collaborateur",
	"client.member":           "Changer les droits d'un collaborateur",
	"client.password":         "Changer le mot de passe d'un client",
	"client.reset":            "Demander un lien de mot de passe",
	"client.2fa.on":           "Activer la double authentification d'un client",
	"client.2fa.off":          "Retirer la double authentification d'un client",
	"client.2fa.codes":        "Refaire les codes de secours d'un client",
	"client.identity":         "Changer les connexions externes d'un client",
	"client.passkey":          "Changer les clés d'accès d'un client",
	"client.session.end":      "Fermer des sessions d'un client",
	"client.follow":           "Suivre le compte du fournisseur de connexion",
	"client.token":            "Changer les jetons d'API d'un client",
	"client.device":           "Changer les notifications d'un appareil",
	"client.mail":             "Changer les e-mails d'un client",
	"client.alerts":           "Changer les alertes de consommation d'un client",
	"client.form":             "Envoyer un formulaire d'extension",
	"client.request":          "Envoyer une demande à l'équipe",
	"client.unrequest":        "Annuler une demande à l'équipe",
	"client.restart":          "Demander un redémarrage",
	"client.backup":           "Demander une sauvegarde",
	"client.restore":          "Demander une restauration",
	"client.download":         "Demander une sauvegarde à télécharger",
	"client.export":           "Demander un export",
	"client.protect":          "Demander de protéger une sauvegarde",
	"client.unprotect":        "Demander de ne plus protéger une sauvegarde",
	"client.handover.offer":   "Proposer de céder un service",
	"client.handover.accept":  "Accepter de recevoir un service",
	"client.handover.confirm": "Confirmer la cession d'un service",
	"client.handover.cancel":  "Annuler la cession d'un service",

	"cloudflare.link":   "Relier un compte Cloudflare",
	"cloudflare.unlink": "Retirer un compte Cloudflare",
	"dns.record":        "Changer un enregistrement DNS",
	"dns.record.back":   "Remettre un enregistrement DNS",
	"hostname.link":     "Relier un nom de domaine à un service",
	"hostname.auto":     "Laisser Cairn relier un nom de domaine",

	"export.start":    "Exporter un serveur",
	"export.download": "Télécharger un export",
	"export.delete":   "Supprimer un export",

	"extension.install":        "Installer une extension",
	"extension.update":         "Mettre à jour une extension",
	"extension.auto":           "Régler les mises à jour d'une extension",
	"extension.channel":        "Changer le canal d'une extension",
	"extension.command":        "Lancer une commande d'extension",
	"extension.configure":      "Configurer une extension",
	"extension.disable":        "Arrêter une extension",
	"extension.enable":         "Démarrer une extension",
	"extension.events.drop":    "Oublier les événements en échec d'une extension",
	"extension.events.retry":   "Renvoyer les événements en échec d'une extension",
	"extension.forget":         "Effacer un secret d'une extension",
	"extension.form":           "Envoyer un formulaire d'extension",
	"extension.networks":       "Changer les adresses permises à une extension",
	"extension.restart":        "Redémarrer une extension",
	"extension.revoke":         "Révoquer une extension",
	"extension.rights":         "Changer les droits de l'équipe dans une extension",
	"extension.rollback":       "Revenir à la version d'avant d'une extension",
	"extension.uninstall":      "Désinstaller une extension",
	"extension.webhook":        "Créer l'adresse d'appel d'une extension",
	"extension.webhook.remove": "Retirer l'adresse d'appel d'une extension",

	"finance.add":    "Inscrire une écriture",
	"finance.cancel": "Annuler une écriture",
	"finance.refund": "Inscrire un remboursement",
	"finance.sync":   "Importer les paiements",

	"handover.done":   "Terminer la cession d'un service",
	"handover.refuse": "Refuser la cession d'un service",

	"incident.action":  "Changer les actions à faire d'un incident",
	"incident.machine": "Changer les machines touchées par un incident",
	"incident.note":    "Ajouter une note à un incident",
	"incident.review":  "Écrire le bilan d'un incident",

	"inventory.refresh": "Relire les systèmes",

	"ip.range":        "Enregistrer une plage d'adresses",
	"ip.range.remove": "Retirer une plage d'adresses",
	"ip.reserve":      "Réserver une adresse IP",
	"ip.release":      "Libérer une adresse IP",

	"job.cancel": "Arrêter une opération",
	"job.resume": "Reprendre une opération",

	"login":       "Connexion à la console",
	"logs.search": "Chercher dans les logs",

	"manual.customer": "Saisir un client",
	"manual.service":  "Saisir un service",
	"manual.machine":  "Saisir une machine",
	"manual.remove":   "Retirer une fiche saisie à la main",

	"netguard.link.create": "Autoriser une liaison entre serveurs",
	"netguard.link.delete": "Retirer une liaison entre serveurs",
	"netguard.node.create": "Protéger un node",
	"netguard.node.revoke": "Ne plus protéger un node",

	"notice.create": "Publier une annonce ou un incident",
	"notice.update": "Mettre à jour une annonce ou un incident",

	"overdue.run": "Suspension des impayés",

	"portal.2fa.off":      "Retirer la double authentification d'un client",
	"portal.invite":       "Inviter un client",
	"portal.uninvite":     "Annuler l'invitation d'un client",
	"portal.revoke":       "Retirer l'accès d'un client",
	"portal.password":     "Donner un nouveau mot de passe à un client",
	"portal.letter":       "Changer le texte d'un e-mail aux clients",
	"portal.mail":         "Régler les e-mails de l'espace client",
	"portal.provider":     "Régler une connexion externe des clients",
	"portal.settings":     "Régler l'espace client",
	"portal.theme.add":    "Ajouter un thème à l'espace client",
	"portal.theme.remove": "Retirer un thème de l'espace client",

	"proposal.add":     "Demander une action à l'équipe",
	"proposal.approve": "Accepter une action demandée",
	"proposal.refuse":  "Refuser une action demandée",

	"runbook.create": "Créer une procédure",
	"runbook.change": "Modifier une procédure",
	"runbook.delete": "Supprimer une procédure",
	"runbook.start":  "Commencer une procédure",
	"runbook.end":    "Finir une procédure",

	"selfbackup.create":   "Sauvegarder Cairn",
	"selfbackup.download": "Télécharger une sauvegarde de Cairn",
	"selfbackup.restore":  "Restaurer Cairn",
	"selfbackup.settings": "Régler la sauvegarde de Cairn",
	"selfbackup.test":     "Essayer une restauration de Cairn",
	"selfbackup.verify":   "Vérifier une sauvegarde de Cairn",

	"server.create": "Créer un serveur",
	"server.use":    "Changer l'usage d'un serveur",

	"settings.alerts":     "Régler les alertes",
	"settings.assistant":  "Régler l'assistant",
	"settings.brand":      "Changer l'apparence",
	"settings.catalogues": "Changer les catalogues d'extensions",
	"settings.channel":    "Régler un canal d'alerte",
	"settings.check":      "Changer une surveillance",
	"settings.finance":    "Régler les finances",
	"settings.github":     "Changer le jeton GitHub",
	"settings.import":     "Reprendre les réglages d'un fichier",
	"settings.jobs":       "Changer le nombre de copies à la fois",
	"settings.link":       "Relier un service à un serveur",
	"settings.menu":       "Changer le menu",
	"settings.monthly":    "Régler le dossier du mois",
	"settings.pause":      "Mettre un système en pause",
	"settings.players":    "Régler le compte des joueurs",
	"settings.remove":     "Retirer un réglage",
	"settings.resume":     "Reprendre la lecture d'un système",
	"settings.signin":     "Régler la connexion externe de l'équipe",
	"settings.source":     "Régler un système connecté",
	"settings.tasks":      "Régler les tâches",
	"settings.test":       "Essayer un réglage",
	"settings.usage":      "Changer les seuils des mesures",

	"sla.create":  "Promettre une disponibilité",
	"sla.update":  "Modifier une disponibilité promise",
	"sla.end":     "Arrêter une disponibilité promise",
	"sla.exclude": "Exclure une coupure du calcul",
	"sla.include": "Compter de nouveau une coupure",

	"status.page":             "Régler la page de statut",
	"status.component.create": "Ajouter une ligne à la page de statut",
	"status.component.update": "Modifier une ligne de la page de statut",
	"status.component.move":   "Déplacer une ligne de la page de statut",
	"status.component.remove": "Retirer une ligne de la page de statut",

	"task.launch": "Lancer une tâche",

	"ticket.link":   "Relier un ticket à un client",
	"ticket.unlink": "Détacher un ticket d'un client",

	"token.create": "Créer un jeton d'API",
	"token.revoke": "Révoquer un jeton d'API",

	"transfer.start":  "Transférer un serveur",
	"transfer.accept": "Valider un transfert",
	"transfer.return": "Revenir en arrière sur un transfert",
	"transfer.refuse": "Refuser un import demandé par un client",

	"user.create":       "Créer un compte",
	"user.disable":      "Désactiver un compte",
	"user.roles":        "Changer les rôles d'un compte",
	"user.password":     "Changer le mot de passe d'un compte",
	"user.2fa.on":       "Activer la double authentification d'un compte",
	"user.2fa.off":      "Retirer la double authentification d'un compte",
	"user.2fa.codes":    "Refaire les codes de secours d'un compte",
	"user.external.on":  "Relier un compte à une connexion externe",
	"user.external.off": "Retirer la connexion externe d'un compte",
}

func auditLabel(action string) string {
	if label, ok := auditLabels[action]; ok {
		return label
	}
	if name, ok := strings.CutPrefix(action, "task."); ok {
		if t, ok := taskInfoOf(name); ok {
			return t.Label
		}
	}
	return action
}

// actor is who did something, in words.
type actor struct {
	ByKind string // not a person: an automation, an extension, a customer, Cairn
	ByName string
}

// actorNames gives the name of each of these authors: a person as they are,
// an automation, an extension or a customer by its name when this account
// may read it.
func (s *Server) actorNames(ctx context.Context, v *viewer, by []string) (map[string]actor, error) {
	var rules []automate.Rule
	var exts []store.Extension
	out := map[string]actor{}
	for _, who := range by {
		if _, done := out[who]; done {
			continue
		}
		kind, id, ok := strings.Cut(who, ":")
		a := actor{ByName: who}
		if !ok {
			if who == "cairn" {
				a = actor{ByKind: "Cairn"}
			}
			out[who] = a
			continue
		}
		var err error
		switch kind {
		case "automation":
			a = actor{ByKind: "Automatisation"}
			if rules == nil && s.Automations != nil {
				if rules, err = s.Automations.Store.AutomationRules(ctx); err != nil {
					return nil, err
				}
			}
			if i := slices.IndexFunc(rules, func(r automate.Rule) bool { return r.ID == id }); i >= 0 && v.CanRead(store.PermAutomations) && maySeeRule(v, rules[i]) {
				a.ByName = rules[i].Name
			}
		case "extension":
			a = actor{ByKind: "Extension", ByName: id}
			if st, ok := s.proposalStore(); ok && exts == nil {
				if exts, err = st.Extensions(ctx); err != nil {
					return nil, err
				}
			}
			if i := slices.IndexFunc(exts, func(e store.Extension) bool { return e.ID == id }); i >= 0 {
				if m, err := extension.ManifestOf(exts[i], exts[i].Version); err == nil {
					a.ByName = m.Name
				}
			}
		case "client":
			a = actor{ByKind: "Client", ByName: id}
			if ts, ok := s.portalStore(); ok && v.CanRead(store.PermCustomers) {
				if acc, err := ts.ClientByID(ctx, id); err == nil { // may be gone since
					a.ByName = firstNonEmpty(acc.Email, id)
				}
			}
		case "api": // api:<name of the token>/<id>
			a = actor{ByKind: "Jeton d'API", ByName: id}
			if i := strings.LastIndexByte(id, '/'); i > 0 {
				a.ByName = id[:i]
			}
		case "user":
			a = actor{ByKind: "Compte", ByName: id}
		case "invitation":
			a = actor{ByKind: "Invitation", ByName: id}
		case "cairn":
			a = actor{ByKind: "Cairn"}
		}
		out[who] = a
	}
	return out, nil
}

type auditRow struct {
	store.AuditEvent
	actor
	Label      string
	ActorURL   string // what else they did
	TargetName string // of a service, a server, a machine, a customer
	TargetURL  string
	On         actor // the target, when it is an account, an automation, an extension
}

// namedTarget: this target has the same form as an author.
func namedTarget(target string) bool {
	kind, _, ok := strings.Cut(target, ":")
	return ok && slices.Contains([]string{"automation", "client", "extension", "user"}, kind)
}

// auditRows says the events in words. ix may be nil: the targets then keep
// their reference.
func (s *Server) auditRows(ctx context.Context, v *viewer, ix *index, events []store.AuditEvent) []auditRow {
	by := make([]string, 0, 2*len(events))
	for _, e := range events {
		if by = append(by, e.Actor); namedTarget(e.Target) {
			by = append(by, e.Target)
		}
	}
	names, err := s.actorNames(ctx, v, by)
	if err != nil { // the log stays readable
		s.Logf("web: audit: %v", err)
	}
	out := make([]auditRow, len(events))
	for i, e := range events {
		row := auditRow{AuditEvent: e, actor: actor{ByName: e.Actor}, Label: auditLabel(e.Action)}
		if a, ok := names[e.Actor]; ok {
			row.actor = a
		}
		if namedTarget(e.Target) {
			row.On = names[e.Target]
		} else if ix != nil {
			row.TargetName, row.TargetURL = ix.refName(e.Target)
		}
		out[i] = row
	}
	return out
}

// refName names a service, a server, a machine or a customer, with the
// address of its page when this account may open it. Nothing for the rest,
// nor for what this account may not read.
func (ix *index) refName(ref string) (name, page string) {
	if x, ok := ix.services[ref]; ok {
		if page = ix.link(store.PermCustomers, "/facturation/services/"+refURL(x.Ref)); page != "" {
			name = firstNonEmpty(x.Name, x.Product)
		}
		return name, page
	}
	if x, ok := ix.customers[ref]; ok {
		if page = ix.link(store.PermCustomers, "/facturation/clients/"+refURL(x.Ref)); page != "" {
			name = firstNonEmpty(x.Name, x.Email)
		}
		return name, page
	}
	if x, ok := ix.servers[ref]; ok {
		name, page = ix.targetName(x.Ref)
	} else if i := slices.IndexFunc(ix.inv.VMs, func(vm core.VM) bool { return vm.Ref.String() == ref }); i >= 0 {
		name, page = ix.targetName(ix.inv.VMs[i].Ref)
	}
	if ix.link(store.PermInfra, page) == "" {
		return "", ""
	}
	return name, page
}
