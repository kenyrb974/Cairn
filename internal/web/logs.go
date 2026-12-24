package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/logs"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
)

// The logs page searches the log sources on request. Nothing it reads is
// stored; each search is written to the audit log, without its words.

const (
	logsPath    = "/infra/logs"
	logsTimeout = 25 * time.Second
	logTime     = "2006-01-02T15:04:05" // <input type="datetime-local" step="1">
)

var logPeriods = []struct {
	Value, Label string
	For          time.Duration
}{
	{"15m", "15 dernières minutes", 15 * time.Minute},
	{"1h", "Dernière heure", time.Hour},
	{"6h", "6 dernières heures", 6 * time.Hour},
	{"24h", "24 dernières heures", 24 * time.Hour},
	{"7d", "7 derniers jours", 7 * 24 * time.Hour},
	{"30d", "30 derniers jours", logs.MaxPeriod},
	{"dates", "Entre deux dates", 0},
}

type logPart struct {
	Text string
	Hit  bool // matches what was searched
}

type logLine struct {
	When             string
	Machine, Service string
	Parts            []logPart
	Around           string // the same place, one minute before and after
}

type logsData struct {
	Account  bool // false: nobody is logged in, nothing is read
	Sources  []option
	Machines []option
	Services []option
	Levels   []option
	Periods  []option
	Q        string
	From, To string // form values
	Personal bool
	Searched bool
	Error    string
	Lines    []logLine
	Hidden   int
	Next     string
	Start    time.Time
	End      time.Time
}

// logSources names the sources that hold logs and are not paused.
func (s *Server) logSources() []string {
	if s.Settings == nil {
		return nil
	}
	var out []string
	for _, x := range s.Settings.State().Sources {
		if x.Type == "loki" && !x.Paused && x.Err == nil {
			out = append(out, x.Name)
		}
	}
	return out
}

func (s *Server) logsPage(w http.ResponseWriter, r *http.Request) {
	_, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	who := viewerOf(r)
	d := logsData{Account: !who.Anonymous}
	if names := s.logSources(); d.Account && len(names) > 0 && s.Operator != nil {
		if !s.logLimiter.allow(who.Name(), s.Now()) {
			d.Error = "Trop de recherches à la suite : attends quelques secondes."
		}
		s.searchLogs(r, &d, names)
	}
	s.render(w, r, http.StatusOK, "logs", view{Title: "Logs", Nav: "logs", Snapshot: snap, Data: d})
}

// searchLogs fills the page. With d.Error already set, only the form is.
func (s *Server) searchLogs(r *http.Request, d *logsData, names []string) {
	qv := r.URL.Query()
	get := func(k string) string { return strings.TrimSpace(qv.Get(k)) }
	name := get("source")
	if !slices.Contains(names, name) {
		name = names[0]
	}
	for _, n := range names {
		d.Sources = append(d.Sources, option{Value: n, Label: n, Selected: n == name})
	}
	level := logs.Level(get("niveau"))
	if level != logs.Errors && level != logs.Warnings {
		level = logs.Any
	}
	d.Levels = []option{{Label: "Toutes les lignes", Selected: level == logs.Any},
		{Value: string(logs.Warnings), Label: "Erreurs et avertissements", Selected: level == logs.Warnings},
		{Value: string(logs.Errors), Label: "Erreurs", Selected: level == logs.Errors}}
	d.Q, d.Personal = get("q"), get("perso") != ""
	_, asked := qv["periode"]
	d.Searched = asked && d.Error == ""

	period := get("periode")
	i := slices.IndexFunc(logPeriods, func(p struct {
		Value, Label string
		For          time.Duration
	}) bool {
		return p.Value == period
	})
	if i < 0 {
		i = 1
	}
	for j, p := range logPeriods {
		d.Periods = append(d.Periods, option{Value: p.Value, Label: p.Label, Selected: i == j})
	}
	refuse := func(msg string) {
		if d.Error == "" {
			d.Error = msg
		}
		d.Searched = false
	}
	to := s.Now()
	from := to.Add(-logPeriods[i].For)
	if logPeriods[i].Value == "dates" {
		d.From, d.To = get("debut"), get("fin")
		var err1, err2 error
		from, err1 = s.parseLogTime(d.From)
		if d.To != "" {
			to, err2 = s.parseLogTime(d.To)
		}
		switch {
		case err1 != nil || err2 != nil:
			refuse("Écris la date et l'heure de début, et celles de fin si tu en veux une.")
			to = s.Now()
			from = to.Add(-time.Hour)
		case !from.Before(to):
			refuse("La fin doit venir après le début.")
			to = from.Add(time.Hour)
		case to.Sub(from) > logs.MaxPeriod:
			refuse("Une recherche couvre 30 jours au plus : rapproche les deux dates.")
			from = to.Add(-logs.MaxPeriod)
		}
	}
	if len(d.Q) > logs.MaxText {
		refuse("Le texte cherché est trop long : garde quelques mots.")
	}
	d.Start, d.End = from, to

	q := logs.Query{Machine: get("machine"), Service: get("service"), Terms: logs.Terms(d.Q), Level: level, From: from, To: to}
	ctx, cancel := context.WithTimeout(r.Context(), logsTimeout)
	defer cancel()
	a, _ := s.Operator.Adapter(name)
	src, ok := a.(logs.Searcher)
	if !ok {
		refuse("Ce système n'est pas joignable pour l'instant.")
		return
	}
	places, err := src.Places(ctx, q.Machine, from, to)
	if err != nil && !errors.Is(err, logs.ErrNoLabels) {
		s.Logf("web: logs: %s: %v", name, err)
		refuse(logsProblem(err))
	}
	d.Machines = placeOptions("Toutes les machines", places.Machines, q.Machine)
	d.Services = placeOptions("Tous les services", places.Services, q.Service)
	if !d.Searched {
		return
	}

	skip := 0
	if ns, err := strconv.ParseInt(get("avant"), 10, 64); err == nil {
		// The next page keeps the period of the first one.
		if start, err := strconv.ParseInt(get("depuis"), 10, 64); err == nil {
			from = time.Unix(0, start)
		}
		if end := time.Unix(0, ns); from.Before(end) && end.Sub(from) <= logs.MaxPeriod {
			q.From, q.To = from, end
			skip, _ = strconv.Atoi(get("vues"))
		}
	}
	page, err := logs.Run(ctx, src, q, skip, d.Personal)
	if errors.Is(err, logs.ErrNoLabels) {
		page, err = logs.Page{}, nil
	}
	if err != nil {
		s.Logf("web: logs: %s: %v", name, err)
		refuse(logsProblem(err))
		return
	}
	// Who read which logs, but not the words: they may be personal data.
	detail := fmt.Sprintf("machine %s, service %s, %s → %s UTC, %d ligne(s)", firstNonEmpty(q.Machine, "toutes"), firstNonEmpty(q.Service, "tous"),
		q.From.UTC().Format("2006-01-02 15:04"), q.To.UTC().Format("2006-01-02 15:04"), len(page.Lines))
	if d.Personal {
		detail += ", données personnelles affichées"
	}
	ev := store.AuditEvent{Time: s.Now().UTC(), Actor: viewerOf(r).Name(), Action: "logs.search", Target: settings.SourceKey(name),
		Step: store.StepDone, OpID: randomToken()[:12], Detail: truncate(detail, 500)}
	if err := s.Store.AppendAudit(ctx, ev); err != nil {
		s.Logf("web: logs: audit: %v", err)
		refuse("L'historique des actions est injoignable : la recherche n'est pas affichée, car elle doit y être notée.")
		return
	}

	d.Hidden, d.Start, d.End = page.Hidden, q.From, q.To
	hit := termsRe(q.Terms)
	keep := url.Values{"source": {name}}
	if d.Personal {
		keep.Set("perso", "1")
	}
	for _, l := range page.Lines {
		around := url.Values{"periode": {"dates"}, "machine": {l.Machine}, "service": {l.Service},
			"debut": {l.At.Add(-time.Minute).In(s.Loc).Format(logTime)}, "fin": {l.At.Add(time.Minute + time.Second).In(s.Loc).Format(logTime)}}
		for k, v := range keep {
			around[k] = v
		}
		d.Lines = append(d.Lines, logLine{When: l.At.In(s.Loc).Format("02/01 15:04:05"), Machine: l.Machine, Service: l.Service, Parts: logParts(l.Text, hit),
			Around: logsPath + "?" + around.Encode()})
	}
	if page.More {
		n := url.Values{}
		for _, k := range []string{"source", "machine", "service", "q", "niveau", "periode", "debut", "fin", "perso"} {
			if v := qv.Get(k); v != "" {
				n.Set(k, v)
			}
		}
		n.Set("depuis", strconv.FormatInt(q.From.UnixNano(), 10))
		n.Set("avant", strconv.FormatInt(page.Next.UnixNano(), 10))
		n.Set("vues", strconv.Itoa(page.Skip))
		d.Next = logsPath + "?" + n.Encode()
	}
}

// parseLogTime reads a local time, with or without seconds: browsers drop
// them when they are zero.
func (s *Server) parseLogTime(v string) (time.Time, error) {
	if t, err := time.ParseInLocation(formTime, v, s.Loc); err == nil {
		return t, nil
	}
	return time.ParseInLocation(logTime, v, s.Loc)
}

func logsProblem(err error) string {
	switch {
	case errors.Is(err, logs.ErrRefused):
		return "Loki refuse cette recherche, souvent parce qu'elle porte sur trop de lignes : choisis une machine, un service ou une période plus courte."
	case errors.Is(err, context.DeadlineExceeded):
		return "Loki n'a pas fini à temps : choisis une machine, un service ou une période plus courte."
	}
	return settings.Explain(err).Error()
}

// maxPlaces bounds a list of the form.
const maxPlaces = 1000

func placeOptions(all string, names []string, current string) []option {
	slices.Sort(names)
	names = names[:min(len(names), maxPlaces)]
	if current != "" && !slices.Contains(names, current) {
		names = append([]string{current}, names...)
	}
	out := []option{{Label: all, Selected: current == ""}}
	for _, n := range names {
		out = append(out, option{Value: n, Label: n, Selected: n == current})
	}
	return out
}

func termsRe(terms []string) *regexp.Regexp {
	if len(terms) == 0 {
		return nil
	}
	quoted := make([]string, len(terms))
	for i, t := range terms {
		quoted[i] = regexp.QuoteMeta(t)
	}
	return regexp.MustCompile("(?i)" + strings.Join(quoted, "|"))
}

func logParts(text string, hit *regexp.Regexp) []logPart {
	if hit == nil {
		return []logPart{{Text: text}}
	}
	var out []logPart
	last := 0
	for _, m := range hit.FindAllStringIndex(text, -1) {
		if m[0] > last {
			out = append(out, logPart{Text: text[last:m[0]]})
		}
		out = append(out, logPart{Text: text[m[0]:m[1]], Hit: true})
		last = m[1]
	}
	if last < len(text) {
		out = append(out, logPart{Text: text[last:]})
	}
	return out
}
