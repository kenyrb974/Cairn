package portal

import (
	"cmp"
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// The history of a customer: who did what from the portal, and how it ended.

const (
	historyKey   = "history"
	historyShown = 50 // per page
)

// record adds a line to the history. What was done is done: a failure is
// only logged, and the audit log has it anyway.
func (s *Server) record(r *http.Request, set tenant.Settings, e tenant.Event) {
	if !set.History {
		return
	}
	now := s.Now().UTC().Truncate(time.Millisecond)
	e.ID, e.At, e.ExpiresAt = cmp.Or(e.ID, tenant.NewID()), now, now.Add(tenant.EventTTL)
	ctx, cancel := detached(r)
	defer cancel()
	if err := s.Store.AddClientEvent(ctx, e); err != nil {
		s.Logf("portal: history (are the rights of deploy/mongo-portal.js up to date?): %v", err)
	}
}

// did is record for the person of this visit, when err is nil.
func (s *Server) did(r *http.Request, v *visit, err error, kind, about string) {
	if err == nil {
		s.record(r, v.set, tenant.Event{Customer: v.access.Customer, Account: v.acc.ID, Kind: kind, About: about})
	}
}

// eventLabels are for the pages, eventNames for the API.
var eventLabels = map[string]string{
	tenant.ActionRestart:      "Redémarrage du serveur",
	tenant.ActionBackup:       "Sauvegarde demandée",
	tenant.ActionRestore:      "Restauration d'une sauvegarde",
	tenant.ActionDownload:     "Téléchargement d'une sauvegarde",
	tenant.ActionExport:       "Export du serveur",
	tenant.ActionLock:         "Sauvegarde protégée",
	tenant.ActionUnlock:       "Protection d'une sauvegarde retirée",
	tenant.EventInvite:        "Collaborateur invité",
	tenant.EventUninvite:      "Invitation annulée",
	tenant.EventJoin:          "Invitation acceptée",
	tenant.EventRevoke:        "Accès retiré",
	tenant.EventMember:        "Droits d'un collaborateur changés",
	tenant.EventToken:         "Jeton d'API créé",
	tenant.EventTokenEnd:      "Jeton d'API révoqué",
	tenant.EventRequest:       "Import d'un serveur demandé",
	tenant.EventRequestEnd:    "Demande d'import annulée",
	tenant.EventHandover:      "Cession d'un service proposée",
	tenant.EventHandoverTaken: "Cession d'un service acceptée",
	tenant.EventHandoverSure:  "Cession d'un service confirmée",
	tenant.EventHandoverEnd:   "Cession d'un service annulée",
	tenant.EventForm:          "Formulaire envoyé",
}

type historyRow struct {
	tenant.Event
	Label  string
	Who    string
	Busy   bool
	Result *flash // nil: nothing more to say than Label
}

// historyOf lists what an access may read: an owner everything, a
// collaborator what was done on their services.
func (s *Server) historyOf(ctx context.Context, a tenant.Access, view *tenant.View, service string) ([]historyRow, error) {
	list, err := s.Store.ClientEvents(ctx, a.Customer)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	var out []historyRow
	for _, e := range list {
		theirs := false
		if view != nil && e.Service != "" {
			_, theirs = view.Service(e.Service)
		}
		if !a.Owner && !theirs || service != "" && e.Service != service {
			continue
		}
		who, known := names[e.Account]
		if !known {
			if acc, err := s.Store.ClientByID(ctx, e.Account); err == nil {
				who = acc.Name
			}
			names[e.Account] = who
		}
		row := historyRow{Event: e, Label: cmp.Or(eventLabels[e.Kind], e.Kind), Who: who, Busy: !e.Over(s.Now())}
		if e.State != "" && !row.Busy {
			row.Result = actionResult(tenant.Entry{State: e.State, Message: e.Message})
		}
		out = append(out, row)
	}
	return out, nil
}

type historyData struct {
	Rows         []historyRow
	Services     []tenant.Service
	Service      string
	Older, Newer int // pages, 0: none
}

func (s *Server) history(w http.ResponseWriter, r *http.Request, v *visit) {
	if !v.set.History {
		s.after(w, r, v, "", msg{}, store.ErrNotFound)
		return
	}
	d := historyData{Services: v.list(), Service: r.URL.Query().Get("service")}
	rows, err := s.historyOf(r.Context(), v.access, v.view, d.Service)
	if err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	n, _ := strconv.Atoi(r.URL.Query().Get("page"))
	n = min(max(1, n), tenant.MaxEvents)
	from := min((n-1)*historyShown, len(rows))
	to := min(from+historyShown, len(rows))
	d.Rows = rows[from:to]
	if to < len(rows) {
		d.Older = n + 1
	}
	if n > 1 {
		d.Newer = n - 1
	}
	s.render(w, r, http.StatusOK, "history", v, page{Title: "Historique", Desc: "Ce qui a été fait depuis cet espace, par qui, et avec quel résultat.", Nav: historyKey, Data: d})
}

type apiEvent struct {
	ID      string     `json:"id"`
	Kind    string     `json:"kind"`
	At      time.Time  `json:"at"`
	By      string     `json:"by"`
	API     bool       `json:"api"`
	Service string     `json:"service,omitempty"`
	About   string     `json:"about,omitempty"`
	State   string     `json:"state,omitempty"`
	Message string     `json:"message,omitempty"`
	EndedAt *time.Time `json:"ended_at,omitempty"`
}

func (s *Server) apiHistory(w http.ResponseWriter, r *http.Request, c *apiCall) {
	if !c.set.History {
		refuse(w, http.StatusNotFound, "not_found", "the hoster does not keep a history")
		return
	}
	// The token of an owner reads all of it, as for the pages of extensions.
	a := c.access
	a.Owner = c.full.Owner
	rows, err := s.historyOf(r.Context(), a, c.view, r.URL.Query().Get("service"))
	if err != nil {
		s.Logf("portal: api: %v", err)
		refuse(w, http.StatusServiceUnavailable, "unavailable", "try again later")
		return
	}
	out := []apiEvent{}
	for _, x := range rows {
		e := apiEvent{x.ID, x.Kind, x.At, x.Who, x.API, x.Service, x.About, x.State, "", x.EndedAt}
		if x.Result != nil {
			e.Message = s.say(s.langOf(r), x.Result.Text)
			if x.Message == "" {
				e.State = tenant.EntryFailed
			}
		}
		out = append(out, e)
	}
	reply(w, c, out)
}
