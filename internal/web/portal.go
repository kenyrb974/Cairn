package web

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/oidc"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/webkit"
)

// The console side of the customer portal: its settings, and who among
// the customers may sign in. The portal itself is package portal, served
// by another process.

func (s *Server) portalStore() (tenant.Store, bool) {
	ts, ok := s.Store.(tenant.Store)
	return ts, ok
}

// --- on the page of a customer -------------------------------------------------

type portalCard struct {
	Open, Ready bool // Ready: links can be made
	Email       string
	HasOwner    bool
	Members     []portalMember
	Pending     []tenant.Invite
}

type portalMember struct {
	ID, Name, Email string
	Owner, TOTP     bool
	Until           *time.Time
}

func (s *Server) portalCard(ctx context.Context, c core.Customer) (*portalCard, error) {
	ts, ok := s.portalStore()
	if !ok {
		return nil, nil
	}
	set, err := ts.PortalSettings(ctx)
	if err != nil {
		return nil, err
	}
	members, pending, err := tenant.Members(ctx, ts, c.Ref.String(), s.Now())
	if err != nil {
		return nil, err
	}
	d := &portalCard{Open: set.Open, Ready: set.PublicURL != "", Email: c.Email, Pending: pending}
	for _, m := range members {
		d.HasOwner = d.HasOwner || m.Access.Owner
		d.Members = append(d.Members, portalMember{m.Access.ID, m.Account.Name, m.Account.Email, m.Access.Owner, m.Account.HasTOTP(), m.Access.ExpiresAt})
	}
	return d, nil
}

// portalChange runs one of the forms of that card. The customer comes from
// the address; do must check that what it changes belongs to them.
func (s *Server) portalChange(w http.ResponseWriter, r *http.Request, do func(ctx context.Context, ts tenant.Store, c core.Customer, actor string) (*flash, error)) {
	ts, ok := s.portalStore()
	ix, _ := s.load(w, r)
	if ix == nil {
		return
	}
	c, known := ix.customers[r.PathValue("ref")]
	if !ok || !known {
		s.notFound(w, r)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	f, err := do(ctx, ts, c, viewerOf(r).Name())
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.Logf("web: portal: %v", err)
		f = &flash{Tone: "error", Title: "Rien n'a été changé.", Lines: []string{err.Error()}}
	}
	s.notify(r, f)
	http.Redirect(w, r, "/facturation/clients/"+url.PathEscape(c.Ref.String()), http.StatusSeeOther)
}

func (s *Server) portalInvite(w http.ResponseWriter, r *http.Request) {
	s.portalChange(w, r, func(ctx context.Context, ts tenant.Store, c core.Customer, actor string) (*flash, error) {
		set, err := ts.PortalSettings(ctx)
		if err != nil {
			return nil, err
		}
		if set.PublicURL == "" {
			return nil, errors.New("L'adresse publique de l'espace client n'est pas encore réglée")
		}
		// Always the address of the billing system: a typed one could hand
		// the services of a customer to someone else.
		link, i, err := tenant.NewInvite(c.Email, c.Ref.String(), tenant.OwnerRights(), "", actor, s.Now())
		if err != nil {
			return nil, err
		}
		err = s.audited(ctx, actor, "portal.invite", c.Ref.String(), "invitation "+i.ID, func() error { return tenant.Send(ctx, ts, i, s.Now()) })
		if err != nil {
			return nil, err
		}
		if set.Mail != nil {
			name := cmp.Or(set.Title, s.Brand.Current().Name, tenant.DefaultTitle)
			err := set.Mail.Send(ctx, s.PortalBox, name, c.Email, set.With(s.Distribution.Portal()).Letter(tenant.LetterInvite, s.lang(), name,
				map[string]string{"lien": set.PublicURL + "/invitation/" + link, "fin": i.ExpiresAt.In(s.Loc).Format("02/01/2006")}), s.Now())
			if err == nil {
				return &flash{Tone: "ok", Title: "Invitation envoyée au client par e-mail. Voici le même lien, si le message n'arrive pas :", Secret: set.PublicURL + "/invitation/" + link,
					Lines: []string{"Il ne sera plus affiché. Il sert une fois et expire dans 7 jours."}}, nil
			}
			s.Logf("web: invitation by e-mail: %v", err)
			return &flash{Tone: "warn", Title: "L'e-mail n'est pas parti : envoie ce lien au client toi-même.", Secret: set.PublicURL + "/invitation/" + link,
				Lines: []string{"Il ne sera plus affiché. Il sert une fois et expire dans 7 jours.", "La cause est dans le journal de Cairn. Vérifie le serveur d'envoi dans Réglages, Espace client."}}, nil
		}
		return &flash{Tone: "ok", Title: "Invitation prête : envoie ce lien au client toi-même.", Secret: set.PublicURL + "/invitation/" + link,
			Lines: []string{"Il ne sera plus affiché. Il sert une fois et expire dans 7 jours."}}, nil
	})
}

// portalAccess finds an access to this very customer.
func portalAccess(ctx context.Context, ts tenant.Store, c core.Customer, id string) (tenant.Access, error) {
	a, err := ts.ClientAccess(ctx, id)
	if err == nil && a.Customer != c.Ref.String() {
		err = store.ErrNotFound
	}
	return a, err
}

func (s *Server) portalRevoke(w http.ResponseWriter, r *http.Request) {
	s.portalChange(w, r, func(ctx context.Context, ts tenant.Store, c core.Customer, actor string) (*flash, error) {
		a, err := portalAccess(ctx, ts, c, r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		err = s.audited(ctx, actor, "portal.revoke", c.Ref.String(), "accès "+a.ID, func() error { return ts.RevokeClientAccess(ctx, a.ID, s.Now().UTC()) })
		f := &flash{Tone: "ok", Title: "Accès retiré, avec effet immédiat."}
		if a.Owner {
			f.Lines = []string{"Les collaborateurs que cette personne avait invités perdent aussi leur accès."}
		}
		return f, err
	})
}

func (s *Server) portalPassword(w http.ResponseWriter, r *http.Request) {
	s.portalChange(w, r, func(ctx context.Context, ts tenant.Store, c core.Customer, actor string) (*flash, error) {
		a, err := portalAccess(ctx, ts, c, r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		ok, err := tenant.Valid(ctx, ts, a, s.Now())
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, store.ErrNotFound
		}
		password := store.GeneratePassword()
		hash, err := store.HashPassword(password)
		if err != nil {
			return nil, err
		}
		err = s.audited(ctx, actor, "portal.password", c.Ref.String(), "compte "+a.Account, func() error { return ts.SetClientPassword(ctx, a.Account, hash) })
		return &flash{Tone: "ok", Title: "Nouveau mot de passe de l'espace client, affiché une seule fois :", Secret: password,
			Lines: []string{"Vérifie que la demande vient bien du client avant de le lui donner. Ses sessions sont fermées."}}, err
	})
}

// portalTOTPOff is for a customer who lost their phone and their codes.
func (s *Server) portalTOTPOff(w http.ResponseWriter, r *http.Request) {
	s.portalChange(w, r, func(ctx context.Context, ts tenant.Store, c core.Customer, actor string) (*flash, error) {
		a, err := portalAccess(ctx, ts, c, r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		if ok, err := tenant.Valid(ctx, ts, a, s.Now()); err != nil || !ok {
			return nil, cmp.Or(err, error(store.ErrNotFound))
		}
		err = s.audited(ctx, actor, "portal.2fa.off", c.Ref.String(), "compte "+a.Account, func() error { return ts.SetClientTOTP(ctx, a.Account, "", nil, nil) })
		return &flash{Tone: "ok", Title: "Double authentification retirée : son mot de passe suffit pour se connecter.",
			Lines: []string{"Ses sessions sont fermées. Il peut la réactiver dans son compte."}}, err
	})
}

func (s *Server) portalUninvite(w http.ResponseWriter, r *http.Request) {
	s.portalChange(w, r, func(ctx context.Context, ts tenant.Store, c core.Customer, actor string) (*flash, error) {
		list, err := ts.InvitesToCustomer(ctx, c.Ref.String())
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(list, func(i tenant.Invite) bool { return i.ID == r.PathValue("id") })
		if i < 0 {
			return nil, store.ErrNotFound
		}
		err = s.audited(ctx, actor, "portal.uninvite", c.Ref.String(), "invitation "+list[i].ID, func() error {
			_, err := ts.CloseClientInvite(ctx, list[i].ID, s.Now().UTC())
			return err
		})
		return &flash{Tone: "ok", Title: "Invitation annulée : son lien ne marche plus."}, err
	})
}

// --- settings --------------------------------------------------------------------

type portalData struct {
	Set        tenant.Settings // what was typed, after a refusal
	Open       bool            // as saved: what the customers get
	Providers  []portalProvider
	New        tenant.Provider
	Error      string // settings form
	AddError   string // provider form
	Identity   []identityOffer
	Offer      string // the one of Identity being filled in, with New and AddError
	Base       string
	Site       tenant.Provider
	SiteError  string // site form
	Previous   string // address of a site put back
	Mail       tenant.Mail
	MailTo     string
	MailError  string   // e-mail form
	Billings   []option // the billing systems a site can speak for
	CanSeal    bool
	IconReady  bool // the logo can become the icon of the application
	Themes     []themeChoice
	Added      int // of Themes, those that are not Cairn's
	Offers     []themeOffer
	ThemeError string
	Modes      []option
	Panels     []tenant.Panel    // every known one, its address empty when not set
	Desks      []tenant.Panel    // same, for the systems of tickets
	Links      []tenant.Shortcut // with empty lines to fill
}

type themeChoice struct {
	brand.Theme
	Selected  bool
	Added     bool // brought from outside: its texts are not Cairn's
	Shipped   bool // by the distribution
	Day, Dark brand.Swatch
}

type portalProvider struct {
	tenant.Provider
	Callback      string
	Logout        string
	Start, Ticket string // for a site
	Site          bool
	Groups        bool   // it can tell them
	Error         string // of its form
	Linked, Only  int    // see tenant.Store.CountLinked
	Leaving       bool   // asks to confirm its removal
}

func (s *Server) renderPortal(w http.ResponseWriter, r *http.Request, code int, change func(*portalData)) {
	ts, ok := s.portalStore()
	if !ok {
		s.notFound(w, r)
		return
	}
	set, err := ts.PortalSettings(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	dist := s.Distribution.Portal()
	d := portalData{Set: set.With(dist), Open: set.Open, CanSeal: s.PortalBox != nil, IconReady: s.Brand.Current().AppIconReady()}
	if d.Set.Title == "" {
		d.Set.Title = cmp.Or(s.Brand.Current().Name, tenant.DefaultTitle)
	}
	for _, p := range set.Providers {
		row := portalProvider{Provider: p, Callback: set.CallbackURL(p.ID), Logout: set.LogoutURL(p.ID), Start: set.StartURL(p.ID), Ticket: set.TicketURL(p.ID),
			Site: p.Kind == tenant.KindSite, Groups: p.Kind != tenant.KindSite && p.OAuth == nil}
		if row.Linked, row.Only, err = ts.CountLinked(r.Context(), p.Key()); err != nil {
			s.fail(w, r, err)
			return
		}
		d.Providers = append(d.Providers, row)
	}
	if set.Mail != nil {
		d.Mail = *set.Mail
	}
	if change != nil {
		change(&d)
	}
	theme := func(c themeChoice) {
		c.Selected = brand.ThemeOf(d.Set.Theme, d.Set.Themes...).ID == c.ID
		c.Day, c.Dark = c.Swatches(s.Brand.Current().Color)
		d.Themes = append(d.Themes, c)
	}
	for _, t := range brand.Themes {
		theme(themeChoice{Theme: t})
	}
	for _, f := range d.Set.Themes {
		theme(themeChoice{Theme: f.Theme(), Added: true, Shipped: slices.Contains(dist.Themes, f)})
	}
	d.Added = len(d.Set.Themes)
	if d.Offers, err = s.themeOffers(r.Context(), d.Set.Themes); err != nil {
		s.fail(w, r, err)
		return
	}
	if d.Identity, err = s.identityOffers(r.Context(), s.langOf(r)); err != nil {
		s.fail(w, r, err)
		return
	}
	for _, m := range [][2]string{{brand.ModeAuto, "Comme l'appareil du client"}, {brand.ModeLight, "Clair"}, {brand.ModeDark, "Sombre"}} {
		d.Modes = append(d.Modes, option{Value: m[0], Label: m[1], Selected: cmp.Or(d.Set.Mode, brand.ModeAuto) == m[0]})
	}
	d.Links = slices.Clone(d.Set.Links)
	for i := 0; i < 2 && len(d.Links) < tenant.MaxShortcuts; i++ {
		d.Links = append(d.Links, tenant.Shortcut{})
	}
	inv, snap, _ := s.loadInventory(r.Context())
	for _, b := range billingSystems(inv) {
		d.Billings = append(d.Billings, option{Value: b, Label: b, Selected: b == d.Site.Billing})
	}
	d.Panels, d.Desks = portalPanels(inv, d.Set.Panels), s.ticketDesks(d.Set.Tickets)
	s.render(w, r, code, "portal", view{Title: "Espace client", Nav: "portal", Snapshot: snap, Data: d})
}

// portalPanels lists the panels that have servers, and those already set,
// whose source may be down.
func portalPanels(inv *core.Inventory, set []tenant.Panel) []tenant.Panel {
	out := slices.Clone(set)
	if inv != nil {
		for _, srv := range inv.Servers {
			src := tenant.PanelSource(srv)
			if srv.UUID != "" && !slices.ContainsFunc(out, func(p tenant.Panel) bool { return p.Source == src }) {
				out = append(out, tenant.Panel{Source: src})
			}
		}
	}
	slices.SortFunc(out, func(a, b tenant.Panel) int { return strings.Compare(a.Source, b.Source) })
	return out
}

func (s *Server) portalPage(w http.ResponseWriter, r *http.Request) {
	s.renderPortal(w, r, http.StatusOK, nil)
}

func (s *Server) portalSave(w http.ResponseWriter, r *http.Request) {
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
	set.Open, set.Title = r.PostFormValue("open") != "", r.PostFormValue("title")
	set.PublicURL, set.Support = r.PostFormValue("public_url"), r.PostFormValue("support")
	set.Theme, set.Mode = r.PostFormValue("theme"), r.PostFormValue("mode")
	set.Requests, set.Handovers = r.PostFormValue("requests") != "", r.PostFormValue("handovers") != ""
	set.BackupRequests = r.PostFormValue("backup_requests") != ""
	set.Restart = r.PostFormValue("restart") != ""
	set.HandoverPaid = r.PostFormValue("handover_paid") != ""
	days, daysErr := strconv.Atoi(cmp.Or(strings.TrimSpace(r.PostFormValue("handover_days")), "0"))
	if daysErr != nil {
		days = -1 // refused below
	}
	set.HandoverDays = days
	set.UsageAlerts = r.PostFormValue("usage_alerts") != ""
	watched, recorded := set.Security, set.History
	set.History = r.PostFormValue("history") != ""
	set.Incidents = r.PostFormValue("incidents") != ""
	set.NoMembers = r.PostFormValue("members") == ""
	set.Security = r.PostFormValue("security") != ""
	set.BackupMake, set.BackupDownload, set.BackupRestore = r.PostFormValue("backup_make") != "", r.PostFormValue("backup_download") != "", r.PostFormValue("backup_restore") != ""
	set.Export = r.PostFormValue("export") != ""
	set.App = r.PostFormValue("app") != ""
	set.SecondFactor = r.PostFormValue("second_factor") != ""
	inv, _, err := s.loadInventory(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	set.Panels = portalPanels(inv, set.Panels)
	for i, p := range set.Panels {
		if urls, sent := r.PostForm["panel:"+p.Source]; sent {
			set.Panels[i].URL = urls[0]
		}
	}
	set.Tickets = s.ticketDesks(set.Tickets)
	for i, p := range set.Tickets {
		if urls, sent := r.PostForm["tickets:"+p.Source]; sent {
			set.Tickets[i].URL = urls[0]
		}
	}
	if labels, urls := r.PostForm["link_label"], r.PostForm["link_url"]; len(labels) > 0 {
		set.Links = []tenant.Shortcut{} // all emptied: none, even if a distribution has some
		for i := range min(len(labels), len(urls)) {
			if strings.TrimSpace(labels[i]+urls[i]) != "" {
				set.Links = append(set.Links, tenant.Shortcut{Label: labels[i], URL: urls[i]})
			}
		}
	}
	set = set.With(s.Distribution.Portal()) // its themes may be chosen
	err = set.Validate()
	if err == nil && set.Requests {
		// The portal seals with this key and never makes it.
		if !s.canAnswer() {
			err = errors.New("Demandes d'import : elles ne sont pas disponibles sur cette installation")
		} else if _, sealErr := s.PortalBox.Seal("", "portal-request"); sealErr != nil {
			err = sealErr
		}
	}
	if err == nil && set.BackupRequests && !s.canAnswer() {
		err = errors.New("Demandes de restauration : elles ne sont pas disponibles sur cette installation")
	}
	if err == nil && set.App {
		err = s.readyPush(&set)
	}
	if err == nil && set.SecondFactor {
		if s.PortalBox == nil {
			err = errors.New("Double authentification : elle n'est pas disponible sur cette installation")
		} else if _, sealErr := s.PortalBox.Seal("", "portal-totp"); sealErr != nil { // makes the key
			err = sealErr
		}
	}
	if err != nil {
		s.renderPortal(w, r, http.StatusUnprocessableEntity, func(d *portalData) { d.Set, d.Error = set, err.Error() })
		return
	}
	set = set.Without(s.Distribution.Portal())
	state := "fermé"
	if set.Open {
		state = "ouvert"
	}
	if set.SecondFactor {
		state += ", double authentification obligatoire"
	}
	err = s.audited(ctx, viewerOf(r).Name(), "portal.settings", "portal", state+", "+set.PublicURL, func() error { return ts.SavePortalSettings(ctx, set) })
	if err == nil && watched && !set.Security {
		err = ts.ForgetClientLogins(ctx, s.Now().Add(time.Hour))
	}
	if err == nil && recorded && !set.History {
		err = ts.ForgetClientEvents(ctx)
	}
	if err == nil {
		var keep []string
		for _, p := range set.Tickets {
			keep = append(keep, p.Source)
		}
		err = ts.ForgetClientTickets(ctx, keep)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	f := &flash{Tone: "ok", Title: "Réglages de l'espace client enregistrés."}
	if set.Open {
		f.Lines = []string{"Il répond tant que « cairn portal » tourne."}
	}
	s.notify(r, f)
	http.Redirect(w, r, "/systeme/espace-client", http.StatusSeeOther)
}

// readyPush makes the key of the notifications, once. One that can no longer
// be opened is replaced: customers then turn theirs on again.
func (s *Server) readyPush(set *tenant.Settings) error {
	if set.PublicURL == "" {
		return errors.New("Application mobile : remplis d'abord l'adresse publique")
	}
	if s.PortalBox == nil {
		return errors.New("Application mobile : elle n'est pas disponible sur cette installation")
	}
	if set.PushKey != nil {
		_, err := set.PushKey.Open(s.PortalBox)
		if err == nil || !errors.Is(err, secret.ErrOpen) && !errors.Is(err, secret.ErrNoKey) {
			return err
		}
	}
	key, err := tenant.NewPushKey(s.PortalBox)
	if err == nil {
		set.PushKey = key
	}
	return err
}

func (s *Server) portalAddProvider(w http.ResponseWriter, r *http.Request) {
	ts, ok := s.portalStore()
	if !ok {
		s.notFound(w, r)
		return
	}
	p := tenant.Provider{ID: r.PostFormValue("id"), Label: r.PostFormValue("label"), Issuer: r.PostFormValue("issuer"), ClientID: r.PostFormValue("client_id"),
		MatchEmail: r.PostFormValue("match_email") != ""}
	refuse := func(text string) {
		s.renderPortal(w, r, http.StatusUnprocessableEntity, func(d *portalData) {
			d.New, d.AddError, d.Base = p, text, r.PostFormValue("base")
			if from := r.PostFormValue("extension"); from != "" {
				d.Offer = from + "/" + r.PostFormValue("provider")
			}
		})
	}
	if r.PostFormValue("extension") != "" {
		if problem, err := s.fromOffer(r, &p); err != nil {
			s.fail(w, r, err)
			return
		} else if problem != "" {
			refuse(problem)
			return
		}
	}
	if s.PortalBox == nil {
		refuse("Cette console a été lancée sans configuration : elle ne peut pas enregistrer de fournisseur.")
		return
	}
	secret := strings.TrimSpace(r.PostFormValue("client_secret"))
	if err := p.Check(); err != nil {
		refuse(err.Error())
		return
	}
	if secret == "" {
		refuse("Secret client : à remplir")
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	set, err := ts.PortalSettings(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if _, exists := set.Provider(p.ID); exists {
		refuse("Ce nom court est déjà pris : retire d'abord l'ancien fournisseur.")
		return
	}
	client := s.PortalOIDC
	if client == nil {
		client = &oidc.Client{}
	}
	check, stop := context.WithTimeout(ctx, 20*time.Second)
	err = client.CheckConfig(check, oidc.Config{Issuer: p.Issuer, OAuth: p.OAuth})
	stop()
	if err != nil {
		refuse("Le fournisseur ne répond pas comme prévu : " + err.Error())
		return
	}
	if p.SealedSecret, err = s.PortalBox.Seal(secret, p.SecretContext()); err != nil {
		s.Logf("web: portal key: %v", err)
		refuse("Secret non enregistré : " + err.Error())
		return
	}
	set.Providers = append(slices.Clone(set.Providers), p)
	err = s.audited(ctx, viewerOf(r).Name(), "portal.provider", "portal:"+p.ID, fmt.Sprintf("ajout, %s, adresses reconnues=%t", p.Issuer, p.MatchEmail), func() error {
		return ts.SavePortalSettings(ctx, set)
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Fournisseur ajouté.", Lines: []string{"Son adresse répond. Le secret, lui, n'est vérifié qu'à la première connexion : essaie-la."}})
	http.Redirect(w, r, "/systeme/espace-client", http.StatusSeeOther)
}

// portalMail saves how the portal writes to customers, once a test message
// has left.
func (s *Server) portalMail(w http.ResponseWriter, r *http.Request) {
	ts, ok := s.portalStore()
	if !ok {
		s.notFound(w, r)
		return
	}
	ma := tenant.Mail{Server: r.PostFormValue("server"), From: r.PostFormValue("from"), Username: r.PostFormValue("username")}
	refuse := func(text string) {
		s.renderPortal(w, r, http.StatusUnprocessableEntity, func(d *portalData) { d.Mail, d.MailTo, d.MailError = ma, r.PostFormValue("to"), text })
	}
	if s.PortalBox == nil {
		refuse("Cette console a été lancée sans configuration : elle ne peut pas enregistrer de fournisseur.")
		return
	}
	if err := ma.Check(); err != nil {
		refuse(err.Error())
		return
	}
	to, err := tenant.CleanEmail(r.PostFormValue("to"))
	if err != nil {
		refuse("Adresse d'essai : adresse e-mail invalide")
		return
	}
	password := r.PostFormValue("password")
	if (ma.Username == "") != (password == "") {
		refuse("Identifiant et mot de passe : remplis les deux, ou aucun")
		return
	}
	// Sealed even without a password, which makes the key the portal needs.
	sealed, err := s.PortalBox.Seal(password, ma.SecretContext())
	if err != nil {
		s.Logf("web: portal key: %v", err)
		refuse("Secret non enregistré : " + err.Error())
		return
	}
	if password != "" {
		ma.SealedPassword = sealed
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	set, err := ts.PortalSettings(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	name := cmp.Or(set.Title, s.Brand.Current().Name, tenant.DefaultTitle)
	if err := ma.Send(ctx, s.PortalBox, name, to, tenant.TestLetter(name), s.Now()); err != nil {
		refuse("L'essai n'est pas parti, rien n'est enregistré : " + err.Error())
		return
	}
	set.Mail = &ma
	if err := s.audited(ctx, viewerOf(r).Name(), "portal.mail", "portal", ma.Server+", "+ma.From, func() error { return ts.SavePortalSettings(ctx, set) }); err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Envoi d'e-mails activé.", Lines: []string{"Le message d'essai est parti : vérifie qu'il arrive, et pas dans les indésirables."}})
	http.Redirect(w, r, "/systeme/espace-client", http.StatusSeeOther)
}

func (s *Server) portalMailOff(w http.ResponseWriter, r *http.Request) {
	ts, ok := s.portalStore()
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	set, err := ts.PortalSettings(ctx)
	if err == nil && set.Mail != nil {
		set.Mail = nil
		err = s.audited(ctx, viewerOf(r).Name(), "portal.mail", "portal", "retrait", func() error { return ts.SavePortalSettings(ctx, set) })
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Envoi d'e-mails arrêté, son mot de passe est effacé de Cairn."})
	http.Redirect(w, r, "/systeme/espace-client", http.StatusSeeOther)
}

// billingSystems lists the "system:instance" that have customers.
func billingSystems(inv *core.Inventory) []string {
	var out []string
	if inv == nil {
		return nil
	}
	for _, c := range inv.Customers {
		if !c.Ref.Manual() {
			out = append(out, c.Ref.System+":"+c.Ref.Instance)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

const sameSite = "Confirme que c'est le même site, avec les mêmes numéros de client : sinon, quelqu'un d'autre entrerait dans leurs comptes."

// siteTrace is what the audit log keeps of a site: enough to put it back
// with its linked accounts.
func siteTrace(p tenant.Provider) string {
	t := p.Issuer + ", clients de " + p.Billing
	if p.Origin != "" {
		t += ", comptes liés depuis " + p.Origin
	}
	return t
}

// portalAddSite lets the hoster's own site sign customers in. Cairn draws
// the key, so that it is long enough and used nowhere else.
func (s *Server) portalAddSite(w http.ResponseWriter, r *http.Request) {
	ts, ok := s.portalStore()
	if !ok {
		s.notFound(w, r)
		return
	}
	p := tenant.Provider{Kind: tenant.KindSite, ID: r.PostFormValue("id"), Label: r.PostFormValue("label"), Issuer: r.PostFormValue("issuer"), Billing: r.PostFormValue("billing")}
	refuse := func(text string) {
		s.renderPortal(w, r, http.StatusUnprocessableEntity, func(d *portalData) {
			d.Site, d.SiteError, d.Previous = p, text, strings.TrimSpace(r.PostFormValue("previous"))
		})
	}
	if s.PortalBox == nil {
		refuse("Cette console a été lancée sans configuration : elle ne peut pas enregistrer de fournisseur.")
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	inv, _, err := s.loadInventory(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !slices.Contains(billingSystems(inv), p.Billing) {
		p.Billing = ""
	}
	if err := p.Check(); err != nil {
		refuse(err.Error())
		return
	}
	set, err := ts.PortalSettings(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if set.PublicURL == "" {
		refuse("L'adresse publique de l'espace client n'est pas encore réglée")
		return
	}
	if _, exists := set.Provider(p.ID); exists {
		refuse("Ce nom court est déjà pris : retire d'abord l'ancien fournisseur.")
		return
	}
	// A site that was removed, and comes back at another address.
	if from := strings.TrimSpace(r.PostFormValue("previous")); from != "" && from != p.Issuer {
		if err := tenant.CheckURL(from); err != nil {
			refuse("Ancienne adresse : " + err.Error())
			return
		}
		p.Origin = from
		linked, _, err := ts.CountLinked(ctx, p.Key())
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if linked == 0 {
			refuse("Aucun compte n'est lié à cette ancienne adresse, avec ce nom court et cette facturation. Vérifie les trois : l'historique de Cairn garde ceux du retrait.")
			return
		}
		if r.PostFormValue("same_site") == "" {
			refuse(sameSite)
			return
		}
	}
	key := webkit.Token()
	if p.SealedSecret, err = s.PortalBox.Seal(key, p.SecretContext()); err != nil {
		s.Logf("web: portal key: %v", err)
		refuse("Secret non enregistré : " + err.Error())
		return
	}
	set.Providers = append(slices.Clone(set.Providers), p)
	err = s.audited(ctx, viewerOf(r).Name(), "portal.provider", "portal:"+p.ID, "ajout du site "+siteTrace(p), func() error {
		return ts.SavePortalSettings(ctx, set)
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Site ajouté. Voici sa clé, affichée une seule fois :", Secret: key,
		Lines: []string{"Mets-la dans les réglages du serveur de ton site, jamais dans une page. Pour la changer, ou si ton site change d'adresse, ne le retire pas : passe par « Régler un fournisseur »."}})
	http.Redirect(w, r, "/systeme/espace-client", http.StatusSeeOther)
}

func (s *Server) portalRemoveProvider(w http.ResponseWriter, r *http.Request) {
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
	p, ok := set.Provider(id)
	if !ok {
		s.notFound(w, r)
		return
	}
	_, only, err := ts.CountLinked(ctx, p.Key())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if only > 0 && r.PostFormValue("confirm") == "" {
		s.renderPortal(w, r, http.StatusUnprocessableEntity, func(d *portalData) {
			for i := range d.Providers {
				d.Providers[i].Leaving = d.Providers[i].ID == id
			}
		})
		return
	}
	trace, lines := "retrait", []string{"Les clients qui n'ont pas de mot de passe ne peuvent plus se connecter : donne-leur-en un depuis leur fiche."}
	if p.Kind == tenant.KindSite {
		trace += " du site " + siteTrace(p)
		lines = append(lines, fmt.Sprintf("Pour le remettre avec ses comptes liés : même nom court, même facturation, et cette ancienne adresse : %s", cmp.Or(p.Origin, p.Issuer)))
	}
	set.Providers = slices.DeleteFunc(slices.Clone(set.Providers), func(p tenant.Provider) bool { return p.ID == id })
	err = s.audited(ctx, viewerOf(r).Name(), "portal.provider", "portal:"+id, trace, func() error { return ts.SavePortalSettings(ctx, set) })
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Fournisseur retiré, son secret est effacé de Cairn.", Lines: lines})
	http.Redirect(w, r, "/systeme/espace-client", http.StatusSeeOther)
}
