package web

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/expiry"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tasks"
)

// Expirations: domain names and certificates with the date they end. The
// dates are read by the "expiry" task; this page only shows them.

type expiryRow struct {
	store.Expiry
	State expiry.State
	Label string // name, with the port when it is not the usual one
	At    time.Time
	Day   finance.Date // the same when typed: a day, whatever the time zone
	Days  int
	Typed bool
	Stale bool // the last reading failed: At is an older one
	Notes []string
	URL   string // of the hostname
}

type expiryData struct {
	KPIs    []kpi
	Rows    []expiryRow
	Pager   pager
	Q       string
	Kinds   []option
	States  []option
	None    int // names without HTTPS, left out of the list
	Any     bool
	Checked time.Time // last run
	Failed  bool
	Running bool

	Known    bool // the settings can be read
	On       bool
	Channel  bool // an alert channel takes these messages
	CanRun   bool
	Settings bool // the viewer may change the settings
}

var expiryStateLabels = map[expiry.State]string{
	expiry.Expired: "Expiré",
	expiry.Soon:    "Bientôt",
	expiry.Unknown: "Date inconnue",
	expiry.OK:      "En règle",
	expiry.None:    "Pas de HTTPS",
}

var expiryStateTones = map[expiry.State]string{expiry.Expired: "bad", expiry.Soon: "warn", expiry.Unknown: "info", expiry.OK: "ok", expiry.None: "muted"}

func (r expiryRow) StateLabel() string { return expiryStateLabels[r.State] }
func (r expiryRow) Tone() string       { return expiryStateTones[r.State] }
func (r expiryRow) KindLabel() string {
	if r.Kind == store.ExpiryDomain {
		return "Domaine"
	}
	return "Certificat"
}

// sentence writes a text of package expiry as a sentence of its own.
func sentence(s string) string {
	if s == "" {
		return ""
	}
	r := []rune(s)
	return strings.ToUpper(string(r[0])) + string(r[1:]) + "."
}

const edgeNote = "Certificat de Cloudflare : celui de ton serveur, derrière, ne se voit pas d'ici."

func newExpiryRow(e store.Expiry, o expiry.Options, now time.Time) expiryRow {
	row := expiryRow{Expiry: e, State: expiry.StateOf(e, o, now), Label: expiry.HostPort(e)}
	row.At, row.Typed = expiry.Date(e)
	if !row.At.IsZero() {
		row.Days = expiry.Days(row.At, now)
	}
	if row.Typed {
		row.Day = finance.Date{Time: row.At.UTC()}
	}
	row.Stale = !row.Typed && !row.At.IsZero() && e.Reason != ""
	if e.Reason != "" && !row.Typed {
		row.Notes = append(row.Notes, sentence(expiry.ReasonTexts[e.Reason]))
	}
	switch e.Reason {
	case expiry.ReasonPrivate:
		row.Notes = append(row.Notes, "Écris ce nom dans les réglages pour le suivre quand même.")
	case expiry.ReasonNoRegistry, expiry.ReasonNotFound, expiry.ReasonNoDate, expiry.ReasonRefused:
		if !row.Typed {
			row.Notes = append(row.Notes, "Écris sa date de fin dans les réglages.")
		}
	}
	if e.Flag != "" {
		row.Notes = append(row.Notes, sentence(expiry.FlagTexts[e.Flag]))
	}
	if e.Edge && row.State != expiry.None {
		row.Notes = append(row.Notes, edgeNote)
	}
	if e.TriedAt.IsZero() && !row.Typed {
		row.Notes = append(row.Notes, "Pas encore lu.")
	}
	return row
}

func (s *Server) expiries(w http.ResponseWriter, r *http.Request) {
	es, ok := s.Store.(store.ExpiryStore)
	if !ok {
		s.fail(w, r, expiry.ErrStore)
		return
	}
	list, err := es.Expiries(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := viewerOf(r)
	d := expiryData{Any: len(list) > 0, Settings: v.CanWrite(store.PermSettings)}
	o := expiry.Options{}
	if s.Settings != nil {
		st := s.Settings.State()
		if e := st.Tasks.Expiry; e != nil {
			o = e.Options
		}
		d.Known, d.On = true, slices.Contains(st.Tasks.EnabledTasks(), tasks.NameExpiry)
		d.Channel = slices.ContainsFunc(st.AlertConfig().Channels, func(c alert.Channel) bool {
			return len(c.Events) == 0 || slices.Contains(c.Events, alert.KindExpiry)
		})
		d.CanRun = d.On && d.Settings && s.Scheduler != nil
	}
	if s.Scheduler != nil {
		for _, p := range s.Scheduler.Plan() {
			d.Running = d.Running || p.Name == tasks.NameExpiry && p.Running
		}
	}
	o.Defaults()
	if rs, ok := s.Store.(store.TaskRunStore); ok {
		runs, err := rs.TaskRuns(r.Context())
		if err != nil {
			s.fail(w, r, err)
			return
		}
		for _, run := range runs {
			if run.Task == tasks.NameExpiry {
				d.Checked, d.Failed = run.End, !run.OK
			}
		}
	}

	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	hosts := map[string]bool{}
	for _, h := range s.hosts(r.Context(), v, ix) {
		hosts[h.Name] = true
	}

	qv := r.URL.Query()
	q, kind, state := query(qv), qv.Get("type"), expiry.State(qv.Get("etat"))
	count := map[expiry.State]int{}
	var rows []expiryRow
	for _, e := range list {
		row := newExpiryRow(e, o, s.Now())
		count[row.State]++
		if state == "" && row.State == expiry.None || state != "" && row.State != state || kind != "" && e.Kind != kind || q != "" && !contains(row.Label, q) {
			continue
		}
		if e.Kind == store.ExpiryCertificate && hosts[e.Name] {
			row.URL = "/reseau/domaines/" + url.PathEscape(e.Name)
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.State != b.State {
			return slices.Index(expiry.States, a.State) < slices.Index(expiry.States, b.State)
		}
		return a.At.Before(b.At)
	})
	p, lo, hi := paginate(r, len(rows), pageSize)
	d.Rows, d.Pager, d.Q, d.None = rows[lo:hi], p, qv.Get("q"), count[expiry.None]
	tone := func(n int, t string) string {
		if n == 0 {
			return ""
		}
		return t
	}
	link := func(st expiry.State) string { return "/reseau/expirations?etat=" + string(st) }
	d.KPIs = []kpi{
		{Label: "Expirés", Value: num(count[expiry.Expired]), Sub: "à renouveler tout de suite", Icon: "alert", Tone: tone(count[expiry.Expired], "bad"), URL: link(expiry.Expired)},
		{Label: "Bientôt", Value: num(count[expiry.Soon]), Sub: "à renouveler", Icon: "clock", Tone: tone(count[expiry.Soon], "warn"), URL: link(expiry.Soon)},
		{Label: "Date inconnue", Value: num(count[expiry.Unknown]), Sub: "Cairn n'a pas pu la lire", Icon: "search", URL: link(expiry.Unknown)},
		{Label: "En règle", Value: num(count[expiry.OK]), Sub: "rien à faire", Icon: "check", URL: link(expiry.OK)},
	}
	d.Kinds = options(kind, "", "Domaines et certificats", store.ExpiryDomain, "Domaines", store.ExpiryCertificate, "Certificats")
	states := []string{"", "Tous les états"}
	for _, st := range expiry.States {
		states = append(states, string(st), expiryStateLabels[st])
	}
	d.States = options(string(state), states...)
	s.render(w, r, http.StatusOK, "expiry", view{Title: "Expirations", Nav: "expiry", Snapshot: snap, Crumbs: []crumb{{"Domaines et réseau", "/reseau"}}, Data: d})
}

// --- settings -----------------------------------------------------------------

type expiryForm struct {
	Auto                        bool
	DomainDays, CertificateDays int
	Domains, Hosts, Ignore      string // one per line
}

func expiryFormOf(c *tasks.Config) expiryForm {
	o := expiry.Options{}
	if c.Expiry != nil {
		o = c.Expiry.Options
	}
	o.Defaults()
	return expiryForm{Auto: !o.TypedOnly, DomainDays: o.DomainDays, CertificateDays: o.CertificateDays,
		Domains: strings.Join(o.Domains, "\n"), Hosts: strings.Join(o.Hosts, "\n"), Ignore: strings.Join(o.Ignore, "\n")}
}

// expiryFromForm reads the form into o, and returns what to correct. A form
// opened before this section existed leaves o as it is.
func expiryFromForm(v url.Values, o *expiry.Options) string {
	if !v.Has("expiry_domain_days") {
		return ""
	}
	// 0 would mean "not set": it is refused like any other bad number.
	days := func(k string) int {
		n, err := strconv.Atoi(strings.TrimSpace(v.Get(k)))
		if err != nil || n == 0 {
			return -1
		}
		return n
	}
	*o = expiry.Options{DomainDays: days("expiry_domain_days"), CertificateDays: days("expiry_cert_days"), TypedOnly: v.Get("expiry_auto") == "",
		Domains: lines(v.Get("expiry_domains")), Hosts: lines(v.Get("expiry_hosts")), Ignore: lines(v.Get("expiry_ignore"))}
	err := o.Validate()
	switch {
	case err == nil:
		return ""
	case errors.Is(err, expiry.ErrDays):
		return "Expirations : le délai va de 1 à 365 jours."
	case errors.Is(err, expiry.ErrMany):
		return "Expirations : 200 noms au plus par liste."
	}
	return "Expirations : une ligne est illisible. Écris par exemple exemple.gg 2027-03-01 pour un domaine, node1.exemple.fr:8080 pour un certificat, et *.test.exemple.fr pour ignorer des noms."
}
