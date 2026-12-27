package web

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/webkit"
)

// CanMatch reports whether a provider says that it checked an address.
func (p portalProvider) CanMatch() bool { return p.OAuth == nil || p.OAuth.Verified != "" }

// portalChangeProvider changes what a provider decides. Its address and its
// client id stay: they are part of who the linked accounts are. Only a site
// may move, when an administrator says that it is still the same one.
func (s *Server) portalChangeProvider(w http.ResponseWriter, r *http.Request) {
	ts, ok := s.portalStore()
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	set, err := ts.PortalSettings(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	id := r.PathValue("id")
	at := slices.IndexFunc(set.Providers, func(p tenant.Provider) bool { return p.ID == id })
	if at < 0 {
		s.notFound(w, r)
		return
	}
	old := set.Providers[at]
	p, site := old, old.Kind == tenant.KindSite
	p.Label, p.Follow = r.PostFormValue("label"), r.PostFormValue("follow") != ""
	p.MatchEmail = !site && r.PostFormValue("match_email") != "" && portalProvider{Provider: p}.CanMatch()
	p.Group, p.GroupClaim = r.PostFormValue("group"), r.PostFormValue("group_claim")
	refuse := func(text string) {
		s.renderPortal(w, r, http.StatusUnprocessableEntity, func(d *portalData) {
			for i := range d.Providers {
				if d.Providers[i].ID == id {
					d.Providers[i].Provider, d.Providers[i].Error = p, text
				}
			}
		})
	}
	if v := strings.TrimSpace(r.PostFormValue("recheck")); v == "" {
		p.Recheck = 0
	} else if p.Recheck, err = strconv.Atoi(v); err != nil {
		p.Recheck = old.Recheck
		refuse("Redemander au fournisseur : de 0 à 12 heures")
		return
	}
	moved := false
	if to := strings.TrimSpace(r.PostFormValue("issuer")); site && to != "" && to != old.Issuer {
		p.Move(to)
		moved = true
	}
	if err := p.Check(); err != nil {
		refuse(err.Error())
		return
	}
	if p.Group != "" && (p.Group != old.Group || p.Claim() != old.Claim()) {
		p.GroupSince = s.Now().UTC() // whoever is in goes through the new rule
	}
	if moved && r.PostFormValue("same_site") == "" {
		refuse(sameSite)
		return
	}
	key := ""
	if fresh := site && r.PostFormValue("new_key") != ""; moved || fresh {
		if s.PortalBox == nil {
			refuse("Cette console a été lancée sans configuration : elle ne peut pas enregistrer de fournisseur.")
			return
		}
		keep := ""
		if fresh {
			key = webkit.Token()
			keep = key
		} else if keep, err = s.PortalBox.Open(old.SealedSecret, old.SecretContext()); err != nil {
			s.Logf("web: key of %s: %v", id, err)
			refuse("La clé actuelle de ce site ne peut plus être lue : demande aussi une nouvelle clé.")
			return
		}
		if p.SealedSecret, err = s.PortalBox.Seal(keep, p.SecretContext()); err != nil {
			s.Logf("web: portal key: %v", err)
			refuse("Secret non enregistré : " + err.Error())
			return
		}
	}
	secret := strings.TrimSpace(r.PostFormValue("client_secret"))
	if secret != "" && !site {
		if s.PortalBox == nil {
			refuse("Cette console a été lancée sans configuration : elle ne peut pas enregistrer de fournisseur.")
			return
		}
		if p.SealedSecret, err = s.PortalBox.Seal(secret, p.SecretContext()); err != nil {
			s.Logf("web: portal key: %v", err)
			refuse("Secret non enregistré : " + err.Error())
			return
		}
	}
	set.Providers = slices.Clone(set.Providers)
	set.Providers[at] = p
	detail := fmt.Sprintf("réglage, adresses reconnues=%t, suivi=%t, groupe=%q, redemander=%d h, nouveau secret=%t", p.MatchEmail, p.Follow, p.Group, p.Recheck, key != "" || secret != "")
	if moved {
		detail += ", le site passe de " + old.Issuer + " à " + siteTrace(p)
	}
	if err = s.audited(ctx, viewerOf(r).Name(), "portal.provider", "portal:"+id, detail, func() error { return ts.SavePortalSettings(ctx, set) }); err != nil {
		s.fail(w, r, err)
		return
	}
	f := &flash{Tone: "ok", Title: "Fournisseur réglé."}
	if p.GroupSince != old.GroupSince {
		f.Lines = append(f.Lines, "Les sessions ouvertes par ce fournisseur se ferment : chacun se reconnecte, et seuls les membres du groupe entrent.")
	}
	if moved {
		f.Lines = append(f.Lines, "Le site a changé d'adresse et ses comptes liés le restent. Essaie une connexion.")
	}
	if key != "" {
		f.Title, f.Secret = "Fournisseur réglé. Voici la nouvelle clé du site, affichée une seule fois :", key
		f.Lines = append(f.Lines, "L'ancienne clé ne marche plus : mets celle-ci dans les réglages du serveur de ton site.")
	}
	if secret != "" && !site {
		f.Lines = append(f.Lines, "Le nouveau secret n'est vérifié qu'à la prochaine connexion : essaie-la.")
	}
	s.notify(r, f)
	http.Redirect(w, r, "/systeme/espace-client", http.StatusSeeOther)
}
