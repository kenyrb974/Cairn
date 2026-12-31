package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
)

// Support space: the tickets of the connected systems, each with the
// customer behind it when that is certain. Tickets are customers' private
// words: they are read when a page needs them, kept a minute in memory and
// never stored. Cairn never writes to a ticket.

const ticketsPath = "/support/tickets"

// ticketSources is implemented by the operators that reach tickets.
type ticketSources interface {
	TicketReaders() []core.TicketReader
}

const (
	ticketTTL     = time.Minute
	ticketTimeout = 40 * time.Second // of a reading, which outlives the page
	ticketWait    = 20 * time.Second // of the tickets pages
	ticketGlance  = 3 * time.Second  // of the pages that only mention tickets
)

// ticketFeed is what one source gave last.
type ticketFeed struct {
	reader core.TicketReader
	list   core.TicketList
	at     time.Time // of list; zero: never read
	tried  time.Time
	err    error
	busy   chan struct{} // closed when the reading under way ends
}

type ticketCache struct {
	mu    sync.Mutex
	feeds map[string]*ticketFeed
}

// ticketFeeds returns what every source holds, waiting at most wait for
// those that must be read again. A slow or broken source keeps its former
// list.
func (s *Server) ticketFeeds(ctx context.Context, wait time.Duration) []ticketFeed {
	op, ok := s.Operator.(ticketSources)
	if !ok {
		return nil
	}
	readers := op.TicketReaders()
	c := &s.ticketCache
	var busy []chan struct{}
	c.mu.Lock()
	feeds := map[string]*ticketFeed{}
	for _, r := range readers {
		f := c.feeds[r.Name()]
		if f == nil || f.reader != r { // its settings changed: another key may see other tickets
			f = &ticketFeed{reader: r}
		}
		feeds[r.Name()] = f
		if f.busy == nil && (f.tried.IsZero() || s.Now().Sub(f.tried) >= ticketTTL) {
			f.busy = make(chan struct{})
			s.background(func() { s.readTickets(f) })
		}
		if f.busy != nil {
			busy = append(busy, f.busy)
		}
	}
	c.feeds = feeds
	c.mu.Unlock()

	timer := time.NewTimer(wait)
	defer timer.Stop()
waiting:
	for _, b := range busy {
		select {
		case <-b:
		case <-timer.C:
			break waiting
		case <-ctx.Done():
			break waiting
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []ticketFeed
	for _, r := range readers {
		out = append(out, *feeds[r.Name()])
	}
	return out
}

func (s *Server) readTickets(f *ticketFeed) {
	base := s.Base
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithTimeout(base, ticketTimeout)
	defer cancel()
	var list core.TicketList
	err := errors.New("the reading stopped") // a panic, reported by background
	defer func() {
		s.ticketCache.mu.Lock()
		defer s.ticketCache.mu.Unlock()
		f.tried, f.err = s.Now(), err
		if err == nil {
			f.list, f.at = list, f.tried
		}
		close(f.busy)
		f.busy = nil
	}()
	if list, err = f.reader.Tickets(ctx); err != nil {
		s.Logf("web: tickets de %s : %v", f.reader.Name(), err)
	}
}

// ticketErrorFR says what to do about a reading that failed.
func ticketErrorFR(system string, err error) string {
	var se *httpx.StatusError
	switch {
	case errors.Is(err, core.ErrTicketRights) && system == "clientxcms":
		return "La clé d'API ne permet pas de lire les tickets : ajoute-lui tickets:index et tickets:show, et vérifie que son propriétaire peut gérer les tickets dans ClientXCMS."
	case errors.Is(err, core.ErrTicketRights) && system == "paymenter":
		return "La clé d'API ne permet pas de lire les tickets : dans Paymenter, ajoute-lui View Tickets, View Ticket Messages et View Users."
	case errors.Is(err, core.ErrTicketRights) && system == "fossbilling":
		return "La clé d'API ne permet pas de lire les tickets : dans FOSSBilling, donne au groupe de son compte le droit de voir le support."
	case errors.Is(err, core.ErrTicketRights) && system == "discord", system == "discord" && errors.As(err, &se) && se.Code == http.StatusForbidden:
		return "Le bot n'a pas accès : sur Discord, donne-lui « Voir les salons » et « Voir les anciens messages » dans les catégories de tickets."
	case errors.As(err, &se) && se.Code == http.StatusNotFound && system == "discord":
		return "Discord ne trouve pas ce serveur ou ce ticket : il a été fermé, ou le bot n'est pas sur le serveur."
	}
	return settings.Explain(err).Error()
}

// --- rows --------------------------------------------------------------------

var ticketLabels = map[core.TicketStatus]string{core.TicketWaiting: "À répondre", core.TicketAnswered: "Répondu", core.TicketOpen: "Ouvert", core.TicketClosed: "Fermé"}
var ticketTones = map[core.TicketStatus]string{core.TicketWaiting: "warn", core.TicketAnswered: "ok", core.TicketOpen: "info", core.TicketClosed: "muted"}
var priorityLabels = map[string]string{"low": "Basse", "medium": "Moyenne", "high": "Haute"}

type ticketRow struct {
	core.Ticket
	Path        string // its page
	Customer    *core.Customer
	CustomerURL string // "" when the viewer cannot open it
	Service     *core.Service
	ServiceURL  string
	ByHand      bool // tied to the customer in Cairn
}

func (t ticketRow) Label() string   { return ticketLabels[t.Status] }
func (t ticketRow) Tone() string    { return ticketTones[t.Status] }
func (t ticketRow) Urgency() string { return firstNonEmpty(priorityLabels[t.Priority], t.Priority) }
func (t ticketRow) Last() time.Time { return latest(t.OpenedAt, t.UpdatedAt) }
func (t ticketRow) ToAnswer() bool  { return t.Status == core.TicketWaiting }
func (t ticketRow) Closed() bool    { return t.Status == core.TicketClosed }
func (t ticketRow) Linkable() bool  { return t.CustomerRef == "" }
func latest(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// ticketRow ties a ticket to its customer: what the system says, or what a
// person chose. Nothing is guessed from a name or an address.
func (s *Server) ticketRow(ix *index, t core.Ticket) ticketRow {
	row := ticketRow{Ticket: t, Path: ticketsPath + "/" + refURL(t.Ref)}
	ref := t.CustomerRef
	if ref == "" && s.Settings != nil {
		ref = s.Settings.State().TicketLinks[t.LinkKey()]
		row.ByHand = ref != ""
	}
	if row.Customer = ix.customerByRef(ref); row.Customer != nil {
		row.CustomerURL = ix.link(store.PermCustomers, "/facturation/clients/"+refURL(row.Customer.Ref))
	}
	if sv, ok := ix.services[t.ServiceRef]; ok {
		owner := core.SourceRef{System: sv.Ref.System, Instance: sv.Ref.Instance, ID: sv.CustomerID}.String()
		if c := ix.customerOf(sv); sv.CustomerID == "" && c != nil {
			owner = c.Ref.String()
		}
		if owner == ref {
			row.Service, row.ServiceURL = &sv, ix.link(store.PermCustomers, "/facturation/services/"+refURL(sv.Ref))
		}
	}
	return row
}

// ticketRows lists the tickets that keep accepts: those to answer first,
// the longest waiting on top, then the most recent.
func (s *Server) ticketRows(ix *index, feeds []ticketFeed, keep func(ticketRow) bool) []ticketRow {
	var out []ticketRow
	for _, f := range feeds {
		for _, t := range f.list.Tickets {
			if row := s.ticketRow(ix, t); keep(row) {
				out = append(out, row)
			}
		}
	}
	rank := func(t ticketRow) int {
		return slices.Index([]core.TicketStatus{core.TicketWaiting, core.TicketOpen, core.TicketAnswered, core.TicketClosed}, t.Status)
	}
	slices.SortStableFunc(out, func(a, b ticketRow) int {
		if c := cmp.Compare(rank(a), rank(b)); c != 0 {
			return c
		}
		if a.ToAnswer() {
			return a.Last().Compare(b.Last())
		}
		return b.Last().Compare(a.Last())
	})
	return out
}

// ticketNote is about one source, above the list.
type ticketNote struct {
	Source, Text string
	Since        time.Time // the list shown dates from then; zero: nothing to show
	Bad          bool
}

func ticketNotes(feeds []ticketFeed) []ticketNote {
	var out []ticketNote
	for _, f := range feeds {
		n := ticketNote{Source: f.reader.Name(), Since: f.at, Bad: true}
		switch {
		case f.err != nil:
			n.Text = ticketErrorFR(f.reader.System(), f.err)
		case f.at.IsZero():
			n.Text, n.Bad = "La lecture prend plus de temps que prévu : recharge la page dans un instant.", false
		case f.list.Cut:
			n.Text, n.Bad, n.Since = "Trop de tickets ouverts : seuls les plus récents sont affichés.", false, time.Time{}
		default:
			continue
		}
		out = append(out, n)
	}
	return out
}

// --- pages -------------------------------------------------------------------

type ticketsData struct {
	Connected bool
	KPIs      []kpi
	Notes     []ticketNote
	Rows      []ticketRow
	Pager     pager
	Q         string
	States    []option
	Sources   []option
	Owners    []option
}

func (s *Server) ticketRoutes(mux *http.ServeMux) {
	const p = store.PermTickets
	mux.HandleFunc("GET "+ticketsPath, s.space(p, s.tickets))
	mux.HandleFunc("GET "+ticketsPath+"/{ref}", s.space(p, s.ticket))
	mux.HandleFunc("POST "+ticketsPath+"/{ref}/client", s.writer(p, s.ticketLink))
	// Checks PermTickets by reading the ticket under it, and PermAssistant itself.
	mux.HandleFunc("POST "+ticketsPath+"/{ref}/reponse", s.writer(p, s.ticketPrepare))
}

func (s *Server) tickets(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	feeds := s.ticketFeeds(r.Context(), ticketWait)
	q := r.URL.Query()
	state, source, owner := q.Get("etat"), q.Get("source"), q.Get("client")
	d := ticketsData{Connected: len(feeds) > 0, Notes: ticketNotes(feeds), Q: q.Get("q"),
		States: options(state, "", "Tous les tickets ouverts", "waiting", "À répondre", "answered", "Répondus", "closed", "Fermés récemment"),
		Owners: options(owner, "", "Avec ou sans client", "sans", "Sans client relié")}
	pairs := []string{"", "Toutes les sources"}
	for _, f := range feeds {
		pairs = append(pairs, f.reader.Name(), f.reader.Name())
	}
	d.Sources = options(source, pairs...)

	waiting, open, alone := 0, 0, 0
	needle := strings.ToLower(strings.TrimSpace(d.Q))
	rows := s.ticketRows(ix, feeds, func(t ticketRow) bool {
		if !t.Closed() {
			open++
			if t.ToAnswer() {
				waiting++
			}
			if t.Customer == nil {
				alone++
			}
		}
		switch {
		case state == "" && t.Closed(), state != "" && string(t.Status) != state:
			return false
		case source != "" && t.Ref.Instance != source, owner == "sans" && t.Customer != nil:
			return false
		}
		return needle == "" || t.matches(needle)
	})
	tone := func(n int) string {
		if n > 0 {
			return "warn"
		}
		return "ok"
	}
	d.KPIs = []kpi{
		{Label: "À répondre", Value: num(waiting), Sub: "le client attend", Tone: tone(waiting), Icon: "clock", URL: ticketsPath + "?etat=waiting"},
		{Label: "Tickets ouverts", Value: num(open), Sub: "toutes sources", Icon: "chat", URL: ticketsPath},
		{Label: "Sans client relié", Value: num(alone), Sub: "à relier à la main", Icon: "link", URL: ticketsPath + "?client=sans"},
	}
	p, lo, hi := paginate(r, len(rows), pageSize)
	d.Pager, d.Rows = p, rows[lo:hi]
	s.render(w, r, http.StatusOK, "tickets", view{Title: "Tickets", Nav: "tickets", Snapshot: snap, Data: d})
}

func (t ticketRow) matches(needle string) bool {
	texts := []string{t.Subject, t.Ref.ID, t.Contact.Name, t.Contact.ID, t.Department}
	if t.Customer != nil {
		texts = append(texts, t.Customer.Name, t.Customer.Email)
	}
	if t.Service != nil {
		texts = append(texts, t.Service.Name)
	}
	return slices.ContainsFunc(texts, func(s string) bool { return strings.Contains(strings.ToLower(s), needle) })
}

type ticketData struct {
	Row       ticketRow
	Messages  []core.TicketMessage
	Cut       bool
	Hidden    bool // the source keeps the text of some messages to itself
	Problem   string
	Services  []serviceRow // of the customer
	Customers []option
	Error     string
	Case      *ticketCase
}

// findTicket only knows the tickets of the lists: the identifier in the
// address cannot be used to read another Discord channel.
func (s *Server) findTicket(r *http.Request, ix *index) (ticketRow, core.TicketReader, bool) {
	for _, f := range s.ticketFeeds(r.Context(), ticketWait) {
		for _, t := range f.list.Tickets {
			if t.Ref.String() == r.PathValue("ref") {
				return s.ticketRow(ix, t), f.reader, true
			}
		}
	}
	return ticketRow{}, nil, false
}

func (s *Server) ticket(w http.ResponseWriter, r *http.Request) { s.showTicket(w, r, "") }

func (s *Server) showTicket(w http.ResponseWriter, r *http.Request, problem string) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	row, reader, ok := s.findTicket(r, ix)
	if !ok {
		s.notFound(w, r)
		return
	}
	d := ticketData{Row: row, Error: problem, Case: s.ticketCase(r, ix, row)}
	ctx, cancel := context.WithTimeout(r.Context(), ticketWait)
	defer cancel()
	talk, err := reader.Conversation(ctx, row.Ticket)
	if err != nil {
		s.Logf("web: ticket %s : %v", row.Ref, err)
		d.Problem = ticketErrorFR(row.Ref.System, err)
	}
	d.Messages, d.Cut = talk.Messages, talk.Cut
	d.Hidden = slices.ContainsFunc(d.Messages, func(m core.TicketMessage) bool { return m.Hidden })
	if row.Customer != nil && viewerOf(r).CanRead(store.PermCustomers) {
		for _, sv := range ix.customerServices(*row.Customer) {
			d.Services = append(d.Services, ix.serviceRow(sv))
		}
	}
	if s.Settings != nil && row.Linkable() && viewerOf(r).CanWrite(store.PermTickets) {
		if d.Customers = s.customerOptions(ix, ""); len(d.Customers) > 0 {
			d.Customers[0].Label = "Choisir" // one has to be chosen here
		}
	}
	status := http.StatusOK
	if problem != "" {
		status = http.StatusUnprocessableEntity
	}
	s.render(w, r, status, "ticket", view{Title: firstNonEmpty(row.Subject, "Ticket "+row.Ref.ID), Nav: "tickets", Snapshot: snap,
		Crumbs: []crumb{{"Tickets", ticketsPath}}, Data: d})
}

// ticketLink ties the contact of a ticket to a customer, in Cairn only.
func (s *Server) ticketLink(w http.ResponseWriter, r *http.Request) {
	ix, _ := s.load(w, r)
	if ix == nil {
		return
	}
	row, _, ok := s.findTicket(r, ix)
	if !ok || s.Settings == nil || !row.Linkable() {
		s.notFound(w, r)
		return
	}
	customer := strings.TrimSpace(r.PostFormValue("customer"))
	if ix.customerByRef(customer) == nil && (customer != "" || r.PostFormValue("retirer") == "") {
		s.showTicket(w, r, "Ce client n'est pas dans le dernier inventaire : choisis-le dans la liste.")
		return
	}
	key := row.LinkKey()
	act, detail, done := "ticket.link", "customer="+customer, "Client relié. Ses prochains tickets depuis ce compte le seront aussi."
	if row.Contact.ID == "" {
		done = "Client relié à ce ticket."
	}
	if customer == "" {
		act, detail, done = "ticket.unlink", "", "Lien avec le client retiré."
	}
	s.changeSetting(w, r, act, "ticket:"+key, detail, done, row.Path, false, func(ctx context.Context, actor string) error {
		return s.Settings.SaveTicketLink(ctx, key, customer, actor)
	})
}

// --- on the other pages --------------------------------------------------------

type customerTickets struct {
	Rows  []ticketRow
	Notes []ticketNote
	URL   string
}

const customerTicketRows = 8

// ticketsOf is the card of the customer page, nil when it has no place.
func (s *Server) ticketsOf(r *http.Request, ix *index, c core.Customer) *customerTickets {
	if !viewerOf(r).CanRead(store.PermTickets) {
		return nil
	}
	feeds := s.ticketFeeds(r.Context(), ticketGlance)
	if len(feeds) == 0 {
		return nil
	}
	d := &customerTickets{Notes: ticketNotes(feeds), URL: ticketsPath + "?q=" + url.QueryEscape(firstNonEmpty(c.Email, c.Name))}
	d.Rows = s.ticketRows(ix, feeds, func(t ticketRow) bool { return t.Customer != nil && t.Customer.Ref == c.Ref })
	d.Rows = d.Rows[:min(len(d.Rows), customerTicketRows)]
	return d
}

// ticketKPI is the tile of the dashboard. It counts what could be read,
// and says when a source is missing.
func (s *Server) ticketKPI(r *http.Request) (kpi, bool) {
	feeds := s.ticketFeeds(r.Context(), ticketGlance)
	waiting, open, read := 0, 0, 0
	for _, f := range feeds {
		if !f.at.IsZero() {
			read++
		}
		for _, t := range f.list.Tickets {
			switch t.Status {
			case core.TicketWaiting:
				waiting++
				open++
			case core.TicketClosed:
			default:
				open++
			}
		}
	}
	if read == 0 {
		return kpi{}, false
	}
	k := kpi{Label: "Tickets à répondre", Value: num(waiting), Sub: num(open) + " ouvert" + plural(open), Icon: "chat", URL: ticketsPath}
	if waiting > 0 {
		k.Tone = "warn"
	}
	if read < len(feeds) {
		k.Sub = "une source ne répond pas"
	}
	return k, true
}
