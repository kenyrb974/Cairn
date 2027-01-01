package portal

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// list is the services of the view, none when it could not be read.
func (v *visit) list() []tenant.Service {
	if v.view == nil {
		return nil
	}
	return v.view.Services
}

func (s *Server) services(w http.ResponseWriter, r *http.Request, v *visit) {
	s.render(w, r, http.StatusOK, "services", v, page{Title: "Mes services", Desc: "Ce que vous avez chez nous : état, échéance, adresses.", Nav: "services", Data: v.list()})
}

type serviceData struct {
	tenant.Service
	Backups     bool // the access opens these sections
	Protections bool
	Import      bool // a server can be asked for here
	Restart     *actionState
	Usage       bool // measures of its server
	Incidents   []incidentRow
}

func (s *Server) service(w http.ResponseWriter, r *http.Request, v *visit) {
	if v.view != nil {
		// Not theirs and not existing give the same answer.
		if sv, ok := v.view.Service(r.PathValue("id")); ok {
			measured := false
			if v.access.Can(tenant.SecStatistics) {
				_, measured = s.usageOf(r.Context(), v.access.Customer, v.view)[sv.ID]
			}
			incidents, err := s.incidentsOf(r.Context(), v, sv.ID)
			if err != nil {
				s.fail(w, r, v.set, err)
				return
			}
			s.render(w, r, http.StatusOK, "service", v, page{Title: sv.Name, Literal: true, Nav: "services",
				Data: serviceData{sv, v.access.Can(tenant.SecBackups), v.access.Can(tenant.SecProtections), v.set.Requests && v.access.Owner, s.restartOf(r.Context(), v.set, v.access, sv), measured, incidents}})
			return
		}
	}
	s.render(w, r, http.StatusNotFound, "error", v, page{Title: "Page introuvable", Nav: "services", Data: "Ce service n'existe pas, ou n'est pas compris dans votre accès."})
}

// --- statistics -------------------------------------------------------------------

// unmeasured is what customers expect here, when Cairn has no measure.
var unmeasured = []string{"cpu", "memory", "disk", "network", "players"}

type stats struct {
	Active, Stopped, Total int
	NextDue                *time.Time
	Backups                int
	BackupBytes            int64
	Rows                   []statRow
	Usage                  []usageRow
	Players                bool // counted on one of them
}

type usageRow struct {
	Service tenant.Service
	tenant.Usage
}

type statRow struct {
	Service tenant.Service
	Count   int
	Bytes   int64
}

func statsOf(list []tenant.Service, now time.Time) stats {
	st := stats{Total: len(list)}
	for _, sv := range list {
		switch sv.Status {
		case core.StatusActive:
			st.Active++
			if sv.Due.After(now) && (st.NextDue == nil || sv.Due.Before(*st.NextDue)) {
				due := sv.Due
				st.NextDue = &due
			}
		case core.StatusSuspended, core.StatusExpired:
			st.Stopped++
		}
		row := statRow{Service: sv}
		for _, b := range sv.Backups.List {
			if b.Status == core.BackupOK && !b.Failed() {
				row.Count++
				row.Bytes += b.Size
			}
		}
		st.Backups += row.Count
		st.BackupBytes += row.Bytes
		st.Rows = append(st.Rows, row)
	}
	return st
}

func (s *Server) statistics(w http.ResponseWriter, r *http.Request, v *visit) {
	st, usage := statsOf(v.list(), s.Now()), s.usageOf(r.Context(), v.access.Customer, v.view)
	for _, sv := range v.list() {
		if u, ok := usage[sv.ID]; ok {
			st.Usage = append(st.Usage, usageRow{sv, u})
			st.Players = st.Players || u.CountsPlayers()
		}
	}
	s.render(w, r, http.StatusOK, "statistics", v, page{Title: "Mes statistiques", Desc: "Vos services et vos sauvegardes en chiffres.", Nav: "statistics", Data: st})
}

// --- backups and protections ----------------------------------------------------------

const backupsShown = 50 // per service

func (s *Server) protections(w http.ResponseWriter, r *http.Request, v *visit) {
	s.render(w, r, http.StatusOK, "protections", v, page{Title: "Mes protections", Desc: "Ce qui protège vos services et vos données aujourd'hui.", Nav: "protections", Data: v.list()})
}

// --- notifications --------------------------------------------------------------------

type notice struct {
	Key  string // changes when there is something new to say
	Kind string
	Tone string // ok, info, warn, bad
	Text msg
	Body msg       // written by the hoster or an extension
	At   time.Time // zero: nobody knows since when
	URL  string
	Read bool
	// Services an incident or a maintenance reaches, when the hoster says so.
	Services []tenant.Service
}

const (
	dueSoon     = 7 * 24 * time.Hour
	noticeKeep  = 30 * 24 * time.Hour
	maxReadKeys = 500
)

// notices are worked out from the current state each time: nothing is
// sent, and what is fixed disappears by itself.
func (s *Server) notices(ctx context.Context, v *visit) ([]notice, error) {
	out := serviceNotices(v.list(), v.access.Rights, s.Now())
	out = append(out, alarmNotices(v)...)
	out = append(out, s.ticketNotices(ctx, v)...)
	out = append(out, s.extensionNotices(ctx, v)...)
	published, err := s.published(ctx, v)
	out = append(out, published...)
	if err == nil {
		var given []notice
		given, err = s.handoverNotices(ctx, v)
		out = append(out, given...)
	}
	if err == nil {
		var answered []notice
		answered, err = s.requestNotices(ctx, v)
		out = append(out, answered...)
	}
	for i := range out {
		out[i].Read = slices.Contains(v.acc.ReadKeys, out[i].Key)
	}
	slices.SortStableFunc(out, func(a, b notice) int {
		if undated := a.At.IsZero(); undated != b.At.IsZero() { // no date, but true now: first
			if undated {
				return -1
			}
			return 1
		}
		return b.At.Compare(a.At)
	})
	return out, err
}

func serviceNotices(list []tenant.Service, rights tenant.Rights, now time.Time) []notice {
	var out []notice
	for _, sv := range list {
		add := func(section, kind, tone, url string, at time.Time, text msg) {
			if rights.Can(section) {
				n := notice{Key: kind + ":" + sv.ID + ":" + strconv.FormatInt(at.Unix(), 10), Kind: kind, Tone: tone, Text: text, At: at, URL: url}
				if at.After(now) { // suspended by hand before its due date, which is not when it happened
					n.At = time.Time{}
				}
				out = append(out, n)
			}
		}
		page := "/services/" + sv.ID
		switch {
		case sv.Status == core.StatusSuspended:
			add(tenant.SecServices, "service.suspended", "bad", page, sv.Due, m("%s est suspendu.", sv.Name))
		case sv.Status == core.StatusExpired:
			add(tenant.SecServices, "service.expired", "bad", page, sv.Due, m("%s a expiré.", sv.Name))
		case sv.Status != core.StatusActive || sv.Due.IsZero():
		case sv.Unsure(): // it may have been paid since
		case !sv.Due.After(now):
			add(tenant.SecServices, "service.overdue", "bad", page, sv.Due, m("%s : l'échéance du %s est passée.", sv.Name, sv.Due))
		case sv.Due.Sub(now) <= dueSoon:
			add(tenant.SecServices, "service.due", "warn", page, sv.Due.Add(-dueSoon), m("%s : prochaine échéance le %s.", sv.Name, sv.Due))
		}
		if sv.Status != core.StatusActive || sv.BackupsUnsure() {
			continue
		}
		if len(sv.Backups.List) > 0 && sv.Backups.List[0].Failed() {
			b := sv.Backups.List[0]
			add(tenant.SecBackups, "backup.failed", "bad", "/sauvegardes", b.At, m("%s : la dernière sauvegarde a échoué.", sv.Name))
		} else if sv.Backups.Late && sv.Backups.LastOK != nil {
			add(tenant.SecBackups, "backup.late", "warn", "/sauvegardes", *sv.Backups.LastOK, m("%s : aucune sauvegarde réussie depuis le %s.", sv.Name, *sv.Backups.LastOK))
		}
	}
	return out
}

// published are the notices of the status page, once the hoster has made
// both public.
func (s *Server) published(ctx context.Context, v *visit) ([]notice, error) {
	p, err := s.Store.StatusPage(ctx)
	if err != nil || !p.Public {
		return nil, err
	}
	all, err := s.Store.Notices(ctx)
	if err != nil {
		return nil, err
	}
	now := s.Now()
	var out []notice
	for _, n := range all {
		phase := n.Phase(now)
		if !n.Public || phase == status.Cancelled || phase == status.Finished && now.Sub(*n.End()) > noticeKeep {
			continue
		}
		o := notice{Kind: "notice." + string(n.Kind), Text: raw(n.Title), Body: raw(n.Body), At: n.CreatedAt}
		if o.At.IsZero() {
			o.At = n.StartsAt
		}
		if k := len(n.Updates); k > 0 {
			o.At, o.Body = n.Updates[k-1].At, raw(n.Updates[k-1].Body)
		}
		switch {
		case phase == status.Finished:
			o.Tone = "ok"
		case n.Kind == status.KindIncident:
			o.Tone = "bad"
		default:
			o.Tone = "info"
		}
		if o.Services = hitBy(v, n); len(o.Services) > 0 {
			o.URL = incidentsPath + "#" + n.ID
		}
		o.Key = "notice:" + n.ID + ":" + strconv.Itoa(len(n.Updates))
		out = append(out, o)
	}
	return out, nil
}

type notificationsData struct {
	List []notice
	Mail bool // e-mails can be asked for
}

func (s *Server) notifications(w http.ResponseWriter, r *http.Request, v *visit) {
	list, err := s.notices(r.Context(), v)
	if err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	s.render(w, r, http.StatusOK, "notifications", v, page{Title: "Mes notifications", Desc: "Ce qui demande votre attention, et nos annonces.", Nav: "notifications",
		Data: notificationsData{list, s.mails(v.set)}})
}

func (s *Server) markRead(w http.ResponseWriter, r *http.Request, v *visit) {
	list, err := s.notices(r.Context(), v)
	if err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	var keys []string
	for _, n := range list {
		keys = append(keys, n.Key)
	}
	for _, k := range v.acc.ReadKeys { // those of their other spaces
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	if err := s.Store.SetClientReadKeys(r.Context(), v.acc.ID, keys[:min(len(keys), maxReadKeys)]); err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	s.redirect(w, r, v, "/notifications", nil)
}

// --- collaborators --------------------------------------------------------------------

var sectionLabels = map[string]string{
	tenant.SecServices:    "Services",
	tenant.SecStatistics:  "Statistiques",
	tenant.SecBackups:     "Sauvegardes",
	tenant.SecProtections: "Protections",
	tenant.SecRestart:     "Redémarrer les serveurs",

	tenant.SecBackupMake:     "Créer des sauvegardes",
	tenant.SecBackupRestore:  "Restaurer des sauvegardes",
	tenant.SecBackupDownload: "Télécharger des sauvegardes",

	tenant.SecHistory: "Historique",

	tenant.SecPages: "Pages supplémentaires et leurs formulaires",
}

type memberRow struct {
	ID, Name, Email string
	You, Owner      bool
	Removable       bool
	Sections        []string // labels
	AllServices     bool
	Services        []string // names
	Until           *time.Time
}

type membersData struct {
	Members  []memberRow
	Pending  []memberRow
	Services []tenant.Service
	Sections [][2]string // key, label
	Error    msg
	Email    string
	Pages    bool // some of extensions can be given
	Closed   bool // the hoster stopped the invitations
}

// sectionChoices is what an owner can give: to act only where the hoster
// allows it.
func sectionChoices(set tenant.Settings, rights tenant.Rights) [][2]string {
	var out [][2]string
	for _, k := range tenant.Sections {
		if rights.Can(k) && (set.Lets(k)) {
			out = append(out, [2]string{k, sectionLabels[k]})
		}
	}
	return out
}

func (s *Server) members(w http.ResponseWriter, r *http.Request, v *visit) {
	s.showMembers(w, r, http.StatusOK, v, nil)
}

func (s *Server) showMembers(w http.ResponseWriter, r *http.Request, code int, v *visit, problem error) {
	list, pending, err := tenant.Members(r.Context(), s.Store, v.access.Customer, s.Now())
	if err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	var held []string
	for _, x := range list {
		held = append(held, x.Access.Sections...)
	}
	for _, i := range pending {
		held = append(held, i.Sections...)
	}
	pages, given := map[string]string{}, s.pageChoices(r, v, nil)
	for _, c := range s.pageChoices(r, v, held) {
		pages[c[0]] = c[1]
	}
	names := map[string]string{}
	for _, sv := range v.list() {
		refs, _ := v.view.ServiceRefs([]string{sv.ID})
		names[refs[0]] = sv.Name
	}
	row := func(id, name, email string, rights tenant.Rights) memberRow {
		m := memberRow{ID: id, Name: name, Email: email, Owner: rights.Owner, AllServices: rights.AllServices}
		for _, k := range rights.Sections {
			m.Sections = append(m.Sections, cmp.Or(sectionLabels[k], pages[k]))
		}
		for _, ref := range rights.Services {
			if n, ok := names[ref]; ok {
				m.Services = append(m.Services, n)
			}
		}
		return m
	}
	d := membersData{Services: v.list(), Sections: append(sectionChoices(v.set, v.access.Rights), given...), Email: r.PostFormValue("email"), Pages: len(given) > 0, Closed: v.set.NoMembers}
	if problem != nil {
		d.Error = m(problem.Error())
	}
	for _, x := range list {
		m := row(x.Access.ID, x.Account.Name, x.Account.Email, x.Access.Rights)
		m.You, m.Until, m.Removable = x.Account.ID == v.acc.ID, x.Access.ExpiresAt, !x.Access.Owner
		d.Members = append(d.Members, m)
	}
	for _, i := range pending {
		m := row(i.ID, "", i.Email, i.Rights)
		m.Until, m.Removable = &i.ExpiresAt, !i.Owner
		d.Pending = append(d.Pending, m)
	}
	s.render(w, r, code, "members", v, page{Title: "Mes collaborateurs", Desc: "Qui d'autre voit vos services, et ce que chacun peut ouvrir.", Nav: "members", Data: d})
}

func (s *Server) invite(w http.ResponseWriter, r *http.Request, v *visit) {
	if v.set.NoMembers {
		s.after(w, r, v, "", msg{}, store.ErrNotFound)
		return
	}
	if !sameSpace(r, v) {
		s.showMembers(w, r, http.StatusConflict, v, errSpace)
		return
	}
	if v.view == nil {
		s.showMembers(w, r, http.StatusConflict, v, errors.New("Vos services ne sont pas lisibles en ce moment : réessayez plus tard"))
		return
	}
	now := s.Now()
	rights, err := s.rightsForm(r, v, nil)
	if err != nil {
		s.showMembers(w, r, http.StatusUnprocessableEntity, v, err)
		return
	}
	secret, i, err := tenant.NewInvite(r.PostFormValue("email"), v.access.Customer, rights, v.access.ID, "client:"+v.acc.ID, now)
	if err == nil {
		i.AccessUntil, err = accessUntil(r.PostFormValue("days"), now)
	}
	if err == nil {
		err = s.audited(r, v.acc.ID, "client.invite", v.access.Customer, "invitation "+i.ID, func(ctx context.Context) error {
			return tenant.Send(ctx, s.Store, i, now)
		})
	}
	if err != nil {
		if !known(err) {
			s.fail(w, r, v.set, err)
			return
		}
		s.showMembers(w, r, http.StatusUnprocessableEntity, v, err)
		return
	}
	s.did(r, v, nil, tenant.EventInvite, i.Email)
	link := v.set.PublicURL + "/invitation/" + secret
	if s.mails(v.set) && s.invites.Allow(v.acc.ID, now) {
		letter := v.set.Letter(tenant.LetterInvite, s.langOf(r), s.brand(v.set), map[string]string{"lien": link, "fin": s.date(i.ExpiresAt)})
		if err := v.set.Mail.Send(r.Context(), s.Box, s.brand(v.set), i.Email, letter, now); err == nil {
			s.redirect(w, r, v, "/collaborateurs", &flash{Tone: "ok", Secret: link,
				Text: m("Invitation envoyée à %s. Voici le même lien, si le message n'arrive pas : il sert une fois et expire dans 7 jours.", i.Email)})
			return
		} else {
			s.Logf("portal: invitation by e-mail: %v", err)
		}
	}
	s.redirect(w, r, v, "/collaborateurs", &flash{Tone: "ok", Secret: link,
		Text: m("Invitation prête pour %s. Envoyez-lui ce lien vous-même : il ne sera plus affiché, sert une fois et expire dans 7 jours.", i.Email)})
}

func accessUntil(days string, now time.Time) (*time.Time, error) {
	if days == "" || days == "0" {
		return nil, nil
	}
	n, err := strconv.Atoi(days)
	if err != nil || n < 1 || n > 3650 {
		return nil, errors.New("Durée de l'accès : de 1 à 3650 jours, ou 0 pour ne pas la limiter")
	}
	t := now.UTC().Truncate(time.Millisecond).AddDate(0, 0, n)
	return &t, nil
}

// pageChoices are the rights an owner may give on the pages of extensions,
// and those already held whose page is not there now.
func (s *Server) pageChoices(r *http.Request, v *visit, held []string) [][2]string {
	lang := s.langOf(r)
	var out [][2]string
	add := func(key, text, name string) {
		if !slices.ContainsFunc(out, func(c [2]string) bool { return c[0] == key }) {
			out = append(out, [2]string{key, s.say(lang, m(text, name))})
		}
	}
	see, send := "Page « %s »", "Page « %s » : envoyer ses formulaires"
	for _, p := range s.extensionPages(r.Context(), v) {
		if p.Shared {
			add(tenant.SeePage(p.Extension), see, p.LabelIn(lang))
			if p.Forms {
				add(tenant.SendPage(p.Extension), send, p.LabelIn(lang))
			}
		}
	}
	for _, k := range held {
		if id, ok := tenant.PageOf(k); ok && k == tenant.SendPage(id) {
			add(k, send, id)
		} else if ok {
			add(k, see, id)
		}
	}
	return out
}

// rightsForm reads what is given to a collaborator, who had held.
func (s *Server) rightsForm(r *http.Request, v *visit, held []string) (tenant.Rights, error) {
	rights := tenant.Rights{AllServices: r.PostFormValue("scope") == "all", Sections: slices.Clone(r.PostForm["section"])}
	choices := s.pageChoices(r, v, held)
	for _, k := range r.PostForm["section"] {
		id, ok := tenant.PageOf(k)
		if !ok {
			continue
		}
		if !slices.ContainsFunc(choices, func(c [2]string) bool { return c[0] == k }) {
			return rights, errors.New("Pages : choix inconnu")
		}
		if !slices.Contains(rights.Sections, tenant.SeePage(id)) { // nobody sends the forms of a page they do not see
			rights.Sections = append(rights.Sections, tenant.SeePage(id))
		}
	}
	if !rights.AllServices {
		var ok bool
		if rights.Services, ok = v.view.ServiceRefs(r.PostForm["service"]); !ok {
			return rights, errors.New("Services : choix inconnu")
		}
	}
	return rights, nil
}

// memberRemove ends the access of a collaborator to this very customer.
func (s *Server) memberRemove(w http.ResponseWriter, r *http.Request, v *visit) {
	a, err := s.Store.ClientAccess(r.Context(), r.PathValue("id"))
	if err == nil && (a.Customer != v.access.Customer || a.Owner) {
		err = store.ErrNotFound
	}
	if err == nil {
		err = s.audited(r, v.acc.ID, "client.revoke", v.access.Customer, "accès "+a.ID, func(ctx context.Context) error {
			return s.Store.RevokeClientAccess(ctx, a.ID, s.Now().UTC())
		})
		if v.set.History {
			who, _ := s.Store.ClientByID(r.Context(), a.Account)
			s.did(r, v, err, tenant.EventRevoke, who.Name)
		}
	}
	s.after(w, r, v, "/collaborateurs", m("Accès retiré, avec effet immédiat."), err)
}

func (s *Server) inviteCancel(w http.ResponseWriter, r *http.Request, v *visit) {
	list, err := s.Store.InvitesToCustomer(r.Context(), v.access.Customer)
	if err == nil {
		i := slices.IndexFunc(list, func(i tenant.Invite) bool { return i.ID == r.PathValue("id") && !i.Owner })
		if i < 0 {
			err = store.ErrNotFound
		} else {
			err = s.audited(r, v.acc.ID, "client.uninvite", v.access.Customer, "invitation "+list[i].ID, func(ctx context.Context) error {
				_, err := s.Store.CloseClientInvite(ctx, list[i].ID, s.Now().UTC())
				return err
			})
			s.did(r, v, err, tenant.EventUninvite, list[i].Email)
		}
	}
	s.after(w, r, v, "/collaborateurs", m("Invitation annulée."), err)
}

// after answers a form: back to its page, not found, or a failure.
func (s *Server) after(w http.ResponseWriter, r *http.Request, v *visit, to string, done msg, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		s.render(w, r, http.StatusNotFound, "error", v, page{Title: "Page introuvable", Data: "Cette page n'existe pas."})
	case err != nil:
		s.fail(w, r, v.set, err)
	default:
		s.redirect(w, r, v, to, &flash{Tone: "ok", Text: done})
	}
}

// --- account ----------------------------------------------------------------------------

type accountData struct {
	HasPassword bool
	Factor      bool // second factor on
	CanFactor   bool
	MustFactor  bool // the hoster asks for it
	CodesLeft   int
	Mails       []mailRow // empty when the portal sends none
	Providers   []providerRow
	Tokens      []tenant.Token
	Sections    [][2]string
	API         string
	Error       msg
}

type mailRow struct {
	ID, Label string
	On        bool
}

var mailLabels = map[string]string{
	tenant.MailServices:  "Mes services : suspension, échéance",
	tenant.MailBackups:   "Mes sauvegardes : échec, retard",
	tenant.MailIncidents: "Incidents et maintenances qui touchent mes services",
	tenant.MailNews:      "Annonces et incidents",
	tenant.MailUsage:     "Consommation au-dessus de mes seuils",
	tenant.MailSecurity:  "Connexion depuis un nouvel appareil",
	tenant.MailRequests:  "Réponses à mes demandes",
	tenant.MailPages:     "Nouvelles des pages supplémentaires",
}

type providerRow struct {
	ID, Label string
	Linked    *tenant.Identity
	Last      bool // the only way left to sign in
	Key       string
}

func (s *Server) account(w http.ResponseWriter, r *http.Request, v *visit) {
	s.showAccount(w, r, http.StatusOK, v, nil)
}

func (s *Server) showAccount(w http.ResponseWriter, r *http.Request, code int, v *visit, problem error) {
	d := accountData{HasPassword: v.acc.PasswordHash != "", Factor: v.acc.HasTOTP(), CanFactor: s.canSeal(), MustFactor: v.set.SecondFactor, CodesLeft: len(v.acc.RecoveryCodes), Sections: sectionChoices(v.set, v.access.Rights), API: v.set.PublicURL + "/api/v1/services"}
	if len(s.extensionPages(r.Context(), v)) > 0 {
		d.Sections = append(d.Sections, [2]string{tenant.SecPages, sectionLabels[tenant.SecPages]})
	}
	if problem != nil {
		d.Error = m(problem.Error())
	}
	if s.mails(v.set) {
		for _, k := range tenant.MailKinds {
			if !s.offers(r.Context(), v, k) {
				continue
			}
			d.Mails = append(d.Mails, mailRow{k, mailLabels[k], slices.Contains(v.acc.MailKinds, k)})
		}
	}
	for _, p := range v.set.Providers {
		row := providerRow{ID: p.ID, Label: p.Label, Key: v.sess.linkKey(p.ID)}
		for _, i := range v.acc.Identities {
			if i.Provider == p.Key() {
				row.Linked, row.Last = &i, !canUnlink(v.set, v.acc, p.Key())
			}
		}
		d.Providers = append(d.Providers, row)
	}
	tokens, err := s.Store.TokensOfAccess(r.Context(), v.access.ID)
	if err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	for _, t := range tokens {
		if t.Active(s.Now()) {
			d.Tokens = append(d.Tokens, t)
		}
	}
	s.render(w, r, code, "account", v, page{Title: "Mon compte", Nav: "account", Data: d})
}

// canUnlink: another way to sign in must remain.
func canUnlink(set tenant.Settings, a tenant.Account, provider string) bool {
	return a.PasswordHash != "" || slices.ContainsFunc(a.Identities, func(i tenant.Identity) bool {
		return i.Provider != provider && set.Offers(i.Provider)
	})
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request, v *visit) {
	if !s.targets.Allow("pw:"+v.acc.ID, s.Now()) {
		s.showAccount(w, r, http.StatusTooManyRequests, v, errors.New("Trop de tentatives. Réessayez dans une minute."))
		return
	}
	if v.acc.PasswordHash != "" && !s.password(r.Context(), v.acc, r.PostFormValue("current")) {
		s.showAccount(w, r, http.StatusUnprocessableEntity, v, errors.New("Mot de passe actuel incorrect"))
		return
	}
	hash, err := s.newPassword(r)
	if err != nil {
		s.showAccount(w, r, http.StatusUnprocessableEntity, v, err)
		return
	}
	err = s.audited(r, v.acc.ID, "client.password", "client:"+v.acc.ID, "", func(ctx context.Context) error {
		return s.Store.SetClientPassword(ctx, v.acc.ID, hash)
	})
	if err == nil {
		v.acc.PasswordHash = hash
		s.restamp(r, v) // the others end
	}
	s.after(w, r, v, "/compte", m("Mot de passe enregistré. Vos autres sessions sont fermées."), err)
}

func (s *Server) externalUnlink(w http.ResponseWriter, r *http.Request, v *visit) {
	p, ok := v.set.Provider(r.PathValue("provider"))
	if !ok {
		s.after(w, r, v, "", msg{}, store.ErrNotFound)
		return
	}
	if !canUnlink(v.set, v.acc, p.Key()) {
		s.showAccount(w, r, http.StatusConflict, v, errors.New("Définissez d'abord un mot de passe : c'est votre seul moyen de connexion"))
		return
	}
	err := s.audited(r, v.acc.ID, "client.identity", "client:"+v.acc.ID, "retrait "+p.ID, func(ctx context.Context) error {
		return s.Store.RemoveClientIdentity(ctx, v.acc.ID, p.Key())
	})
	if err == nil && v.sess.provider == p.Key() {
		if v.acc.PasswordHash == "" { // nothing else vouches for this session
			s.forget(r, v.sess.id)
			http.Redirect(w, r, "/connexion", http.StatusSeeOther)
			return
		}
		// The one asking stays, the others opened this way end.
		s.keep(r, v.sess.id, func(x *session) { x.provider = "" })
	}
	s.after(w, r, v, "/compte", m("Connexion externe retirée. Les autres sessions ouvertes par elle sont fermées."), err)
}

func (s *Server) tokenCreate(w http.ResponseWriter, r *http.Request, v *visit) {
	if !sameSpace(r, v) {
		s.showAccount(w, r, http.StatusConflict, v, errSpace)
		return
	}
	days, _ := strconv.Atoi(r.PostFormValue("days"))
	secret, t, err := tenant.NewToken(v.access, r.PostFormValue("name"), r.PostForm["section"], days, s.Now())
	if err == nil {
		var tokens []tenant.Token
		if tokens, err = s.Store.TokensOfAccess(r.Context(), v.access.ID); err != nil {
			s.fail(w, r, v.set, err)
			return
		}
		if len(slices.DeleteFunc(tokens, func(t tenant.Token) bool { return !t.Active(s.Now()) })) >= tenant.MaxTokens {
			err = errors.New("10 jetons au plus : révoquez-en un d'abord")
		}
	}
	if err != nil {
		s.showAccount(w, r, http.StatusUnprocessableEntity, v, err)
		return
	}
	err = s.audited(r, v.acc.ID, "client.token", v.access.Customer, "création "+t.ID+" ("+strings.Join(t.Sections, ",")+")", func(ctx context.Context) error {
		return s.Store.CreateClientToken(ctx, t)
	})
	s.did(r, v, err, tenant.EventToken, t.Name)
	if err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	s.redirect(w, r, v, "/compte", &flash{Tone: "ok", Text: m("Jeton créé. Copiez-le maintenant : il ne sera plus affiché."), Secret: secret})
}

var errSpace = errors.New("Vous avez changé d'espace dans un autre onglet. Vérifiez celui-ci, puis recommencez.")

// sameSpace: a form that opens a door names the space it was shown for, which
// another tab may have changed since.
func sameSpace(r *http.Request, v *visit) bool {
	id := r.PostFormValue("espace")
	return id == v.access.ID || id == "" && len(v.accesses) == 1
}

func (s *Server) tokenRevoke(w http.ResponseWriter, r *http.Request, v *visit) {
	tokens, err := s.Store.TokensOfAccess(r.Context(), v.access.ID) // theirs only
	if err == nil {
		i := slices.IndexFunc(tokens, func(t tenant.Token) bool { return t.ID == r.PathValue("id") })
		if i < 0 {
			err = store.ErrNotFound
		} else {
			err = s.audited(r, v.acc.ID, "client.token", v.access.Customer, "révocation "+tokens[i].ID, func(ctx context.Context) error {
				return s.Store.RevokeClientToken(ctx, tokens[i].ID, s.Now().UTC())
			})
			s.did(r, v, err, tenant.EventTokenEnd, tokens[i].Name)
		}
	}
	s.after(w, r, v, "/compte", m("Jeton révoqué."), err)
}

// switchAccess changes the customer being looked at, among those the
// account may open.
func (s *Server) switchAccess(w http.ResponseWriter, r *http.Request, v *visit) {
	id := r.PostFormValue("access")
	if slices.ContainsFunc(v.accesses, func(a tenant.Access) bool { return a.ID == id }) {
		s.keep(r, v.sess.id, func(x *session) { x.access = id })
	}
	s.redirect(w, r, v, "/", nil)
}
