package web

import (
	"cmp"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/assistant"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/mask"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/store"
)

// What Cairn already knows about a ticket: the incidents, anomalies,
// measures and actions around the services it is about, and the runbooks
// that may answer it. Read when the page opens, within what the viewer may
// see, and never stored. Nothing here comes from an AI model.

const (
	clueActions  = 7 * 24 * time.Hour // how far back actions are shown
	clueServices = 20                 // of a customer, for a ticket about no service in particular
	maxClues     = 25
	maxRunbooks  = 4
	highShare    = 90 // percent of a plan
)

// clue is one fact. Label is a text of Cairn, Name a value.
type clue struct {
	Tone, Label, Name, URL string
	At                     time.Time
}

type ticketCase struct {
	Known    bool // the ticket is tied to services
	Wide     bool // to all those of the customer
	Clues    []clue
	Runbooks []runbookHint
	Missing  bool // something could not be read
	Refs     []string
}

type runbookHint struct {
	Title, When, URL string
	Sure             bool // it answers an anomaly found here
}

// caseServices are those the ticket names, else those of its customer that
// still run.
func (ix *index) caseServices(t ticketRow) (out []core.Service, wide bool) {
	if t.Service != nil {
		return []core.Service{*t.Service}, false
	}
	if t.Customer == nil {
		return nil, false
	}
	for _, sv := range ix.customerServices(*t.Customer) {
		if sv.Status != core.StatusCancelled && len(out) < clueServices {
			out = append(out, sv)
		}
	}
	return out, true
}

func (s *Server) ticketCase(r *http.Request, ix *index, t ticketRow) *ticketCase {
	who := viewerOf(r)
	services, wide := ix.caseServices(t)
	d := &ticketCase{Known: len(services) > 0, Wide: wide}
	failed := func(err error) {
		s.Logf("web: ticket %s : %v", t.Ref, err)
		d.Missing = true
	}
	named, about := map[string]string{}, map[string]bool{} // what each object is called here; the services
	codes := map[string]bool{}
	seen := map[string]bool{}
	for _, sv := range services {
		ref := sv.Ref.String()
		row := ix.serviceRow(sv)
		name := firstNonEmpty(sv.Name, sv.Product, sv.Ref.ID)
		named[ref], about[ref] = name, true
		d.Refs = append(d.Refs, ref)
		if who.CanRead(store.PermCustomers) {
			link := "/facturation/services/" + refURL(sv.Ref)
			switch sv.Status {
			case core.StatusSuspended:
				d.Clues = append(d.Clues, clue{Tone: "warn", Label: "Service suspendu", Name: name, URL: link})
			case core.StatusPending:
				d.Clues = append(d.Clues, clue{Tone: "warn", Label: "Service pas encore livré", Name: name, URL: link})
			}
			if !sv.DueDate.IsZero() && sv.DueDate.Before(s.Now()) && sv.Status == core.StatusActive {
				d.Clues = append(d.Clues, clue{Tone: "warn", Label: "Échéance dépassée", Name: name, URL: link, At: sv.DueDate})
			}
		}
		var machine *core.Node
		if row.Server != nil && !probable(row.Link) {
			ref := row.Server.Ref.String()
			named[ref] = firstNonEmpty(row.Server.Name, name)
			d.Refs = append(d.Refs, ref)
			machine = ix.nodeOf(*row.Server)
			if row.Server.Suspended && who.CanRead(store.PermInfra) {
				d.Clues = append(d.Clues, clue{Tone: "warn", Label: "Serveur suspendu dans le panel", Name: named[ref], URL: row.ServerURL})
			}
		} else if vm := ix.vps(sv.Ref); vm != nil {
			ref := vm.Ref.String()
			named[ref] = firstNonEmpty(vm.Name, name)
			d.Refs = append(d.Refs, ref)
			if vm.Status != "running" && who.CanRead(store.PermInfra) {
				d.Clues = append(d.Clues, clue{Tone: "bad", Label: "VPS arrêté", Name: named[ref], URL: "/infra/nodes/" + refURL(vm.Ref)})
			}
		}
		if machine != nil && machine.Maintenance && !seen[machine.Ref.String()] && who.CanRead(store.PermInfra) {
			seen[machine.Ref.String()] = true
			d.Clues = append(d.Clues, clue{Tone: "warn", Label: "Machine en maintenance dans le panel", Name: firstNonEmpty(machine.Name, machine.FQDN), URL: "/infra/nodes/" + refURL(machine.Ref)})
		}
	}
	if who.CanRead(store.PermIssues) {
		for _, ref := range d.Refs {
			for _, f := range ix.findings[ref] {
				if key := f.Code + f.Message; !seen[key] {
					seen[key], codes[f.Code] = true, true
					d.Clues = append(d.Clues, clue{Tone: sevTone(f.Severity), Label: ruleTextFR[f.Code], Name: named[ref], URL: "/anomalies?code=" + url.QueryEscape(f.Code)})
				}
			}
		}
	}
	if d.Known && who.CanRead(store.PermStatus) {
		list, err := s.noticeClues(r, ix, about)
		if err != nil {
			failed(err)
		}
		d.Clues = append(list, d.Clues...)
	}
	if d.Known && who.CanRead(store.PermInfra) {
		if ms, ok := s.Store.(metrics.Store); ok {
			list, err := ms.UsageNow(r.Context(), s.Now().Add(-3*metrics.Every))
			if err != nil {
				failed(err)
			}
			for _, m := range list {
				name, ok := named[m.Ref.String()]
				if !ok {
					continue
				}
				for _, x := range []struct {
					label string
					share *float64
				}{{"Processeur presque au maximum", m.CPU}, {"Mémoire presque pleine", m.Memory}, {"Disque presque plein", m.Disk}} {
					if x.share != nil && *x.share >= highShare {
						d.Clues = append(d.Clues, clue{Tone: "warn", Label: x.label, Name: fmt.Sprintf("%s · %.0f %%", name, *x.share), URL: performancePath + "/" + refURL(m.Ref), At: m.At})
					}
				}
			}
		}
	}
	if d.Known && who.CanRead(store.PermInfra) {
		list, err := s.recurring(r.Context(), clueActions)
		if err != nil {
			failed(err)
		}
		for _, x := range list {
			if name, ok := named[x.Ref.String()]; ok && x.Unexpected > 0 {
				d.Clues = append(d.Clues, clue{Tone: stopsTone(x), Label: "Arrêts sans demande depuis 7 jours", Name: fmt.Sprintf("%s · %d", name, x.Unexpected), URL: stopsURL(x.Ref), At: x.Last})
			}
		}
	}
	if d.Known && who.CanRead(store.PermAudit) {
		events, err := s.Store.ListAudit(r.Context(), store.AuditFilter{Since: s.Now().Add(-clueActions), Step: store.StepDone})
		if err != nil {
			failed(err)
		}
		slices.SortStableFunc(events, func(a, b store.AuditEvent) int { return b.Time.Compare(a.Time) })
		for _, e := range events {
			if label, ok := systemActions[e.Action]; ok && named[e.Target] != "" {
				d.Clues = append(d.Clues, clue{Tone: "muted", Label: label, Name: named[e.Target], At: e.Time})
			}
		}
	}
	d.Clues = d.Clues[:min(len(d.Clues), maxClues)]

	var err error
	if d.Runbooks, err = s.runbooksFor(r, codes, t.Subject); err != nil {
		failed(err)
	}
	return d
}

func probable(l *core.Link) bool { return l == nil || !l.Safe() }

// noticeClues lists the incidents and maintenances under way, or announced,
// on the machines that carry one of these services.
func (s *Server) noticeClues(r *http.Request, ix *index, about map[string]bool) ([]clue, error) {
	if _, ok := s.statusStore(); !ok {
		return nil, nil
	}
	b, err := s.board(r.Context())
	if err != nil {
		return nil, err
	}
	now := s.Now()
	var out []clue
	for _, n := range b.Notices {
		phase := n.Phase(now)
		if n.Kind != status.KindIncident && n.Kind != status.KindMaintenance || phase != status.Active && phase != status.Scheduled {
			continue
		}
		var nodes []core.Node
		for _, c := range b.Components {
			if slices.Contains(n.Components, c.ID) {
				list, _ := ix.machinesOf(c.Target)
				nodes = append(nodes, list...)
			}
		}
		for _, ref := range n.Machines {
			if x, ok := ix.machine(ref); ok {
				nodes = append(nodes, x)
			}
		}
		if !slices.ContainsFunc(ix.hitBy(nodes), func(row impactRow) bool { return row.Service != nil && about[row.Service.Ref.String()] }) {
			continue
		}
		c := clue{Tone: "bad", Label: "Incident en cours sur sa machine", Name: n.Title, At: n.StartsAt, URL: "/infra/annonces/" + url.PathEscape(n.ID)}
		switch {
		case n.Kind == status.KindMaintenance && phase == status.Scheduled:
			c.Tone, c.Label = "info", "Maintenance prévue sur sa machine"
		case n.Kind == status.KindMaintenance:
			c.Tone, c.Label = "warn", "Maintenance en cours sur sa machine"
		}
		out = append(out, c)
	}
	return out, nil
}

// --- runbooks ----------------------------------------------------------------

// runbooksFor offers the runbooks that answer an anomaly found, then those
// that share words with the subject of the ticket.
func (s *Server) runbooksFor(r *http.Request, codes map[string]bool, subject string) ([]runbookHint, error) {
	rs := s.runbookStore()
	if rs == nil || !viewerOf(r).CanRead(store.PermRunbooks) {
		return nil, nil
	}
	list, err := rs.Runbooks(r.Context())
	if err != nil {
		return nil, err
	}
	type scored struct {
		runbookHint
		score int
	}
	var found []scored
	asked := keywords(subject)
	for _, x := range list {
		h := scored{runbookHint: runbookHint{Title: x.Title, When: x.When, URL: runbookURL(x.ID)}}
		h.Sure = slices.ContainsFunc(x.Codes, func(c string) bool { return codes[c] })
		for w := range keywords(x.Title + " " + x.When) {
			if asked[w] {
				h.score++
			}
		}
		if h.Sure {
			h.score += 1000
		}
		if h.score > 0 {
			found = append(found, h)
		}
	}
	slices.SortStableFunc(found, func(a, b scored) int { return cmp.Compare(b.score, a.score) })
	var out []runbookHint
	for _, h := range found[:min(len(found), maxRunbooks)] {
		out = append(out, h.runbookHint)
	}
	return out, nil
}

// emptyWords say nothing about a problem, in a team that hosts servers.
var emptyWords = map[string]bool{"serveur": true, "serveurs": true, "server": true, "servers": true, "client": true, "clients": true, "probleme": true, "problem": true,
	"aide": true, "help": true, "bonjour": true, "hello": true, "dans": true, "avec": true, "pour": true, "plus": true, "mais": true, "quand": true, "with": true, "when": true, "from": true, "the": true, "this": true,
	"mon": true, "mes": true, "est": true, "les": true, "des": true, "une": true, "sur": true, "pas": true, "not": true, "and": true}

var unaccent = strings.NewReplacer("à", "a", "â", "a", "ä", "a", "ç", "c", "é", "e", "è", "e", "ê", "e", "ë", "e", "î", "i", "ï", "i", "ô", "o", "ö", "o", "ù", "u", "û", "u", "ü", "u")

// keywords cuts a text into words worth comparing. An ending is left out,
// so that "démarre" meets "démarrage".
func keywords(text string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(unaccent.Replace(strings.ToLower(text)), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if utf8.RuneCountInString(w) < 3 || emptyWords[w] {
			continue
		}
		if r := []rune(w); len(r) > 6 {
			w = string(r[:6])
		}
		out[w] = true
	}
	return out
}

// --- suggested reply -----------------------------------------------------------

// ticketPrepare opens a request to the assistant about a ticket: nothing is
// sent before the person reads the masked text and confirms, like any other
// request.
func (s *Server) ticketPrepare(w http.ResponseWriter, r *http.Request) {
	ix, _ := s.load(w, r)
	if ix == nil {
		return
	}
	cfg := s.assistantConfig()
	row, reader, ok := s.findTicket(r, ix)
	if !ok || cfg == nil || !s.canExplain(viewerOf(r)) {
		s.notFound(w, r)
		return
	}
	refuse := func(msg string) {
		s.notify(r, &flash{Tone: "error", Title: msg})
		http.Redirect(w, r, row.Path, http.StatusSeeOther)
	}
	talk, err := reader.Conversation(r.Context(), row.Ticket)
	if err != nil {
		s.Logf("web: ticket %s : %v", row.Ref, err)
		refuse(ticketErrorFR(row.Ref.System, err))
		return
	}
	title := firstNonEmpty(row.Subject, "Ticket "+row.Ref.ID)
	e := &explain{ID: randomToken()[:20], Owner: viewerOf(r).Name(), State: explainDraft, Created: s.Now(), Target: "ticket:" + row.Ref.String(), Title: title, Back: row.Path, Config: *cfg}
	e.Config.Key = ""
	e.ask = assistant.Ask{Question: title, English: s.langOf(r) == "en", Reply: true}
	c := s.ticketCase(r, ix, row)
	for _, ref := range c.Refs[:min(len(c.Refs), 4)] {
		if _, facts, ok := s.facts(r.Context(), ix, ref); ok {
			for _, f := range facts {
				if !slices.Contains(e.ask.Context, f) {
					e.ask.Context = append(e.ask.Context, f)
				}
			}
		}
	}
	for _, x := range c.Clues {
		line := x.Label + " : " + x.Name
		if !x.At.IsZero() {
			line += " (" + s.fmtTime(x.At, "02/01/2006 15:04") + ")"
		}
		e.ask.Context = append(e.ask.Context, line)
	}
	for _, x := range c.Runbooks {
		e.ask.Context = append(e.ask.Context, "Procédure de l'équipe qui pourrait servir : "+x.Title)
	}
	e.offers = s.offersFor(ix, c.Refs[:min(len(c.Refs), 4)], c.Runbooks)
	e.known = knownNames(ix.inv)
	var b strings.Builder
	for _, m := range talk.Messages {
		author := map[core.TicketSide]string{core.SideCustomer: "Client", core.SideStaff: "Équipe", core.SideBot: "Bot"}[m.Side]
		if m.Hidden || strings.TrimSpace(m.Text) == "" {
			continue
		}
		fmt.Fprintf(&b, "[%s, %s]\n%s\n\n", firstNonEmpty(author, "Autre personne"), s.fmtTime(m.At, "02/01/2006 15:04"), m.Text)
		e.known = append(e.known, mask.Known{Kind: mask.KindUser, Value: m.Author})
	}
	e.ask.Log = mask.Clean(strings.TrimSpace(b.String()))
	e.known = append(append(e.known, mask.Known{Kind: mask.KindUser, Value: row.Contact.Name}), mask.Learn(e.ask.Log)...)
	if e.ask.Log == "" {
		refuse("Ce ticket ne contient aucun texte à lire.")
		return
	}
	e.known = slices.DeleteFunc(e.known, func(k mask.Known) bool { return utf8.RuneCountInString(k.Value) < 2 })
	e.build()
	s.explains.add(e, s.Now())
	http.Redirect(w, r, assistantPath+"/"+e.ID, http.StatusSeeOther)
}
