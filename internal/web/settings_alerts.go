package web

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/settings"
)

type channelInfo struct {
	Type, Label, Desc string
	Secret, Help      string
}

var channelInfos = []channelInfo{
	{"discord", "Discord", "Un message dans un salon de ton serveur Discord.", "Adresse du webhook",
		"Dans Discord : Paramètres du serveur, Intégrations, Webhooks, puis « Copier l'URL du webhook »."},
	{"telegram", "Telegram", "Un message dans une conversation, un groupe ou un canal Telegram.", "Jeton du bot",
		"Crée un bot avec @BotFather, copie son jeton, puis ajoute le bot à la conversation."},
	{"ntfy", "ntfy", "Une notification sur tes téléphones et tes navigateurs, par ton serveur ntfy.", "Adresse du sujet",
		"Par exemple https://ntfy.example.com/cairn. Pour un sujet protégé, ajoute son jeton d'accès : https://:tk_…@ntfy.example.com/cairn."},
	{"email", "E-mail", "Un e-mail, par ton serveur d'envoi (SMTP).", "Mot de passe SMTP",
		"Le port 465 ou 587 convient presque toujours. Sans nom d'utilisateur, laisse le mot de passe vide."},
	{"webhook", "Autre outil (webhook)", "Un message JSON envoyé à l'adresse de ton choix.", "Adresse du webhook",
		"L'outil doit accepter une requête POST en JSON."},
}

func channelInfoOf(typ string) (channelInfo, bool) {
	i := slices.IndexFunc(channelInfos, func(c channelInfo) bool { return c.Type == typ })
	if i < 0 {
		return channelInfo{}, false
	}
	return channelInfos[i], true
}

var eventLabels = map[alert.Kind]string{
	alert.KindSource:    "Un système ne répond plus",
	alert.KindDrift:     "Anomalie critique",
	alert.KindAction:    "Action ou tâche échouée",
	alert.KindDue:       "Échéance à payer",
	alert.KindExpiry:    "Domaine ou certificat qui expire",
	alert.KindCapacity:  "Machine saturée ou disque bientôt plein",
	alert.KindStops:     "Serveur ou machine qui s'arrête souvent sans demande",
	alert.KindCheck:     "Adresse surveillée en panne",
	alert.KindTransfer:  "Copie de serveur à valider",
	alert.KindProgress:  "Avancement des copies de serveurs",
	alert.KindExtension: "Message d'une extension",
	alert.KindRequest:   "Demande d'un client à traiter",
	alert.KindIncident:  "Incident, ou panne sans incident déclaré",
}

type channelLine struct {
	Name, Label, Origin string
	Events              []string
	Problem             string
	Removable           bool
}

type alertListData struct {
	Channels      []channelLine
	Types         []channelInfo
	Repeats       []option
	Version       int
	Limits        []limitField // machines to watch
	LimitsVersion int
	Own           []ownLimitsRow // machines with their own limits
	Reads         bool           // something reads the systems regularly
}

func (s *Server) alertList(w http.ResponseWriter, r *http.Request) {
	st := s.Settings.State()
	d := alertListData{Types: channelInfos, Version: st.RepeatMeta.Version, Reads: st.Tasks.SavesInventory(), LimitsVersion: st.UsageLimitsMeta.Version}
	d.Limits, d.Own = limitFieldsOf("", st.UsageLimits), ownLimitsRows(st)
	for _, c := range st.Channels {
		info, _ := channelInfoOf(c.Type)
		l := channelLine{Name: c.Name, Label: info.Label, Origin: originLabels[c.Origin], Removable: c.Origin == settings.Console}
		if c.Err != nil {
			l.Problem = s.sourceProblem(c.Err)
		}
		kinds := c.Events
		if len(kinds) == 0 {
			kinds = alert.Usual
		}
		for _, k := range kinds {
			l.Events = append(l.Events, eventLabels[k])
		}
		d.Channels = append(d.Channels, l)
	}
	d.Repeats = []option{{Value: "0", Label: "Jamais : une fois au début, une fois à la fin"}, {Value: "1h", Label: "Toutes les heures"},
		{Value: "6h", Label: "Toutes les 6 heures"}, {Value: "24h", Label: "Tous les jours"}}
	found := false
	for i, o := range d.Repeats {
		if e, err := time.ParseDuration(o.Value); err == nil && e == st.RepeatEvery {
			d.Repeats[i].Selected, found = true, true
		}
	}
	if !found {
		d.Repeats = append(d.Repeats, option{Value: st.Repeat, Label: fmt.Sprintf("Toutes les %s", humanDuration(st.RepeatEvery)), Selected: true})
	}
	s.render(w, r, http.StatusOK, "settings_alerts", s.settingsView(r, "Alertes", d))
}

// limitsPath is not under alertsPath, where a channel may have any name.
const limitsPath = settingsHome + "/seuils"

type limitField struct {
	what, Name, Label string
	Min, Max, Value   int
}

var limitFields = []limitField{
	{what: metrics.CPUHigh, Name: "cpu", Label: "Processeur, moyenne d'une heure (%)", Min: metrics.MinLimit, Max: metrics.MaxLimit},
	{what: metrics.MemoryHigh, Name: "memory", Label: "Mémoire, moyenne d'une heure (%)", Min: metrics.MinLimit, Max: metrics.MaxLimit},
	{what: metrics.DiskHigh, Name: "disk", Label: "Disque rempli (%)", Min: metrics.MinLimit, Max: metrics.MaxLimit},
	{what: metrics.DiskFull, Name: "full_days", Label: "Disque plein dans moins de (jours)", Min: metrics.MinFullDays, Max: metrics.MaxFullDays},
	{what: metrics.CPUFull, Name: "load_days", Label: "Processeur ou mémoire au seuil dans moins de (jours)", Min: metrics.MinFullDays, Max: metrics.MaxFullDays},
	{what: metrics.CPUHot, Name: "cpu_temp", Label: "Processeur trop chaud (°C)", Min: metrics.MinTemp, Max: metrics.MaxTemp},
	{what: metrics.DiskHot, Name: "disk_temp", Label: "Disque trop chaud (°C)", Min: metrics.MinTemp, Max: metrics.MaxTemp},
}

// limitFieldsOf gives the limits that make sense for a kind of machine, all
// of them for "".
func limitFieldsOf(kind string, l metrics.Limits) []limitField {
	var out []limitField
	for _, f := range limitFields {
		disk := f.what == metrics.DiskHigh || f.what == metrics.DiskFull
		if kind == core.UsageStorage && !disk || kind == core.UsageServer && !disk && f.what != metrics.CPUHigh {
			continue
		}
		f.Value = l.Of(f.what)
		out = append(out, f)
	}
	return out
}

// limitsOf reads the form of these fields over l.
func limitsOf(r *http.Request, fields []limitField, l metrics.Limits) (metrics.Limits, error) {
	to := map[string]*int{metrics.CPUHigh: &l.CPU, metrics.MemoryHigh: &l.Memory, metrics.DiskHigh: &l.Disk, metrics.DiskFull: &l.FullDays,
		metrics.CPUFull: &l.LoadDays, metrics.CPUHot: &l.CPUTemp, metrics.DiskHot: &l.DiskTemp}
	for _, f := range fields {
		raw := strings.TrimSpace(r.PostFormValue(f.Name))
		if raw == "" {
			*to[f.what] = 0 // not watched
			continue
		}
		v, err := strconv.Atoi(raw)
		if err != nil || v == 0 {
			return l, settings.ErrLimits
		}
		*to[f.what] = v
	}
	return l, nil
}

func limitsDetail(l metrics.Limits) string {
	return fmt.Sprintf("cpu=%d memory=%d disk=%d full_days=%d load_days=%d cpu_temp=%d disk_temp=%d", l.CPU, l.Memory, l.Disk, l.FullDays, l.LoadDays, l.CPUTemp, l.DiskTemp)
}

func (s *Server) usageLimitsSave(w http.ResponseWriter, r *http.Request) {
	l, err := limitsOf(r, limitFields, metrics.Limits{})
	if err != nil {
		s.settingsRefused(w, r, err.Error(), alertsPath)
		return
	}
	version := formVersion(r)
	s.changeSetting(w, r, "settings.usage", "setting:"+settings.KeyUsageLimits, limitsDetail(l), "Seuils enregistrés.", alertsPath, false, func(ctx context.Context, actor string) error {
		return s.Settings.SaveUsageLimits(ctx, l, version, actor)
	})
}

// ownLimitsSave gives one machine its own limits, from its page.
func (s *Server) ownLimitsSave(w http.ResponseWriter, r *http.Request) {
	ref := r.PathValue("ref")
	m, found, err := s.lastUsage(r, ref)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !found {
		s.notFound(w, r)
		return
	}
	back := performancePath + "/" + refURL(m.Ref)
	l, err := limitsOf(r, limitFieldsOf(m.Kind, metrics.Limits{}), s.usageLimits().All)
	if err != nil {
		s.settingsRefused(w, r, err.Error(), back)
		return
	}
	version := formVersion(r)
	s.changeSetting(w, r, "settings.usage", ref, limitsDetail(l), "Seuils de cette machine enregistrés.", back, false, func(ctx context.Context, actor string) error {
		return s.Settings.SaveOwnLimits(ctx, ref, firstNonEmpty(m.Name, m.Ref.ID), l, version, actor)
	})
}

// ownLimitsRemove works for a machine that is gone too.
func (s *Server) ownLimitsRemove(w http.ResponseWriter, r *http.Request) {
	ref := r.PathValue("ref")
	if _, ok := s.Settings.State().OwnLimits[ref]; !ok {
		s.notFound(w, r)
		return
	}
	s.changeSetting(w, r, "settings.usage", ref, "own=false", "Cette machine suit de nouveau les seuils communs.", alertsPath, false, func(ctx context.Context, _ string) error {
		return s.Settings.RemoveOwnLimits(ctx, ref)
	})
}

type ownLimitsRow struct {
	URL, Name string       // URL: the reference, escaped
	Fields    []limitField // those that differ from the shared ones
}

func ownLimitsRows(st *settings.State) []ownLimitsRow {
	var out []ownLimitsRow
	for ref, o := range st.OwnLimits {
		row := ownLimitsRow{URL: url.PathEscape(ref), Name: o.Name}
		for _, f := range limitFieldsOf("", o.Limits) {
			if f.Value != st.UsageLimits.Of(f.what) {
				row.Fields = append(row.Fields, f)
			}
		}
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b ownLimitsRow) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.URL, b.URL))
	})
	return out
}

func (s *Server) alertRepeat(w http.ResponseWriter, r *http.Request) {
	repeat, version := r.PostFormValue("repeat"), formVersion(r)
	if repeat == "" {
		s.settingsRefused(w, r, "Choisis un rythme de rappel.", alertsPath)
		return
	}
	s.changeSetting(w, r, "settings.alerts", "setting:"+settings.KeyAlerts, "", "Rappel enregistré.", alertsPath, false, func(ctx context.Context, actor string) error {
		return s.Settings.SaveRepeat(ctx, repeat, version, actor)
	})
}

type eventChoice struct {
	Kind    alert.Kind
	Label   string
	Checked bool
}

type channelFormData struct {
	Info      channelInfo
	In        alert.Channel
	To        string // one address per line
	Events    []eventChoice
	New       bool
	HasSecret bool
	FromFile  bool
	Version   int
	Error     string
	Action    string
}

func (s *Server) channelFormData(r *http.Request) (channelFormData, bool) {
	name := r.PathValue("name")
	d := channelFormData{New: name == "", Action: r.URL.Path}
	if d.New {
		info, ok := channelInfoOf(r.FormValue("type"))
		if !ok {
			return d, false
		}
		d.Info, d.In.Type, d.In.Events = info, info.Type, alert.Usual
		if _, taken := s.Settings.State().Channel(info.Type); !taken && r.Method == http.MethodGet {
			d.In.Name = info.Type
		}
	} else {
		c, ok := s.Settings.State().Channel(name)
		if !ok {
			return d, false
		}
		d.Info, _ = channelInfoOf(c.Type)
		d.In, d.HasSecret, d.FromFile, d.Version = c.Channel, c.Secret() != "", c.Origin == settings.File, c.Meta.Version
		if len(d.In.Events) == 0 {
			d.In.Events = alert.Usual
		}
		d.To = strings.Join(c.To, "\n")
	}
	return d, true
}

func (s *Server) renderChannelForm(w http.ResponseWriter, r *http.Request, status int, d channelFormData) {
	d.Events = nil
	for _, k := range alert.Kinds {
		d.Events = append(d.Events, eventChoice{k, eventLabels[k], slices.Contains(d.In.Events, k)})
	}
	title := "Nouvelle alerte " + d.Info.Label
	if !d.New {
		title = "Régler " + d.In.Name
	}
	s.render(w, r, status, "settings_channel", s.settingsView(r, title, d, crumb{"Alertes", alertsPath}))
}

func (s *Server) channelForm(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("name") == "" && r.FormValue("type") == "" {
		http.Redirect(w, r, alertsPath, http.StatusSeeOther)
		return
	}
	d, ok := s.channelFormData(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	s.renderChannelForm(w, r, http.StatusOK, d)
}

// channelSave sends a test message, then saves.
func (s *Server) channelSave(w http.ResponseWriter, r *http.Request) {
	d, ok := s.channelFormData(r)
	if !ok {
		if r.PathValue("name") == "" {
			s.settingsRefused(w, r, "Choisis d'abord où envoyer les alertes.", alertsPath)
			return
		}
		s.notFound(w, r)
		return
	}
	v := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
	d.Version = formVersion(r)
	if d.New {
		d.In.Name = v("name")
	}
	d.In.ChatID, d.In.SMTP, d.In.Username, d.In.From, d.To = v("chat_id"), v("smtp"), v("username"), v("from"), r.PostFormValue("to")
	d.In.To, d.In.Events = lines(d.To), nil
	for _, k := range r.PostForm["event"] {
		if slices.Contains(alert.Kinds, alert.Kind(k)) {
			d.In.Events = append(d.In.Events, alert.Kind(k))
		}
	}
	refuse := func(msg string) {
		d.Error = msg
		s.renderChannelForm(w, r, http.StatusUnprocessableEntity, d)
	}
	secret := r.PostFormValue("secret")
	ch, err := s.Settings.PrepareChannel(d.In, secret, d.New)
	if err != nil {
		refuse(s.settingError(err))
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	actor := viewerOf(r).Name()
	if !s.testLimiter.allow(actor, s.Now()) {
		refuse("Trop de tests à la suite : attends une minute.")
		return
	}
	target := settings.ChannelKey(ch.Name)
	var shown error
	err = s.audited(ctx, actor, "settings.test", target, ch.Type+" "+ch.SMTP, func() error {
		one := alert.Config{Channels: []alert.Channel{ch}}
		raw := (&alert.Monitor{Notifiers: one.Notifiers(), Now: s.Now, App: s.Brand.Name}).Test(ctx)[ch.Name]
		if raw != nil {
			s.Logf("web: test de %s : %v", target, raw)
		}
		shown = settings.Explain(raw)
		return shown
	})
	if err != nil && shown == nil {
		s.fail(w, r, err)
		return
	}
	if shown != nil {
		refuse(shown.Error())
		return
	}
	detail := ch.Type
	if strings.TrimSpace(secret) != "" {
		detail += ", secret remplacé"
	}
	if err := s.audited(ctx, actor, "settings.channel", target, detail, func() error {
		return s.Settings.SaveChannel(ctx, ch, d.Version, actor)
	}); err != nil {
		refuse(s.settingError(err))
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Message de test envoyé, alerte enregistrée.", Lines: []string{"Vérifie que le message est bien arrivé."}})
	http.Redirect(w, r, alertsPath, http.StatusSeeOther)
}

func (s *Server) channelRemove(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	c, ok := s.Settings.State().Channel(name)
	if !ok || c.Origin != settings.Console {
		s.notFound(w, r)
		return
	}
	done := "Alerte retirée, son secret est effacé de Cairn."
	if c.InFile {
		done = "Réglage de la console retiré : cairn.json s'applique à nouveau."
	}
	s.changeSetting(w, r, "settings.remove", settings.ChannelKey(name), "", done, alertsPath, false, func(ctx context.Context, _ string) error {
		return s.Settings.Remove(ctx, settings.ChannelKey(name))
	})
}
