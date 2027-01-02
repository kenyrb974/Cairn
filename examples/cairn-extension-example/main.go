// Command example is the demonstration extension of Cairn. Each function
// shows one thing an extension can do; copy it to start yours.
// docs/EXTENSION-SDK.md explains the whole kit.
package main

import (
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/sdk"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// The program is written in French. lang/en.json holds its texts in English.
//
//go:embed lang
var files embed.FS

var texts = sdk.MustTexts(files, "lang")

// text is a text in the language of the reader.
func text(lang, text string, args ...any) string { return texts.In(lang)(text, args...) }

func main() {
	x := &example{}
	sdk.Run(sdk.Extension{
		Start:        x.start,
		Event:        x.event,
		Tasks:        map[string]func(context.Context, *sdk.Cairn) error{"check": x.check},
		Jobs:         map[string]func(context.Context, *sdk.Cairn, *sdk.Job) error{"report": report},
		Commands:     map[string]func(context.Context, *sdk.Cairn, []string) (*protocol.View, error){"servers": servers},
		Page:         x.page,
		Form:         x.form,
		Webhook:      x.webhook,
		Widget:       x.widget,
		Portal:       portal,
		PortalForm:   portalForm,
		PortalWidget: portalWidget,
		API:          x.api,
		Stop:         func(_ context.Context, c *sdk.Cairn) { c.Logf("goodbye") },
	})
}

type example struct {
	max int // setting max_suspended

	mu sync.Mutex // events may come while a page is drawn
}

// start runs first. An error here is shown to the administrator.
func (x *example) start(_ context.Context, c *sdk.Cairn) error {
	n, err := strconv.ParseFloat(c.Config("max_suspended"), 64)
	if err != nil || n < 0 {
		return fmt.Errorf("max_suspended: a number of servers expected, not %q", c.Config("max_suspended"))
	}
	x.max = int(n)
	c.Logf("version %s started, with %d permissions", c.Info.Version, len(c.Info.Permissions))
	return nil
}

// --- events and storage ---------------------------------------------------------

// seen is one line of the history kept in the extension's own storage.
type seen struct {
	Time time.Time `json:"time"`
	Type string    `json:"type"`
	What string    `json:"what"`
}

const keep = 50

func (x *example) event(ctx context.Context, c *sdk.Cairn, e protocol.Event) error {
	if e.Type == protocol.EventInventoryUpdated {
		return x.check(ctx, c)
	}
	what := ""
	switch e.Type {
	case protocol.EventServerCreated, protocol.EventServerDeleted:
		var s protocol.Server
		if err := json.Unmarshal(e.Data, &s); err != nil {
			return err // Cairn sends the event again, a few times
		}
		what = s.Name
	case protocol.EventServerUpdated:
		var d struct{ After protocol.Server }
		if err := json.Unmarshal(e.Data, &d); err != nil {
			return err
		}
		what = d.After.Name
	case protocol.EventBackupFailed:
		var b protocol.Backup
		if err := json.Unmarshal(e.Data, &b); err != nil {
			return err
		}
		what = b.Ref
	case protocol.EventPortalForm:
		var f protocol.PortalFormEvent
		if err := json.Unmarshal(e.Data, &f); err != nil {
			return err
		}
		var n contact // what the page of this customer stored
		if _, err := c.Get(ctx, protocol.CustomerKey(f.Customer, "contact"), &n); err != nil {
			return err
		}
		what = f.Customer + " " + n.How
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	var list []seen
	if _, err := c.Get(ctx, "history", &list); err != nil {
		return err
	}
	list = append([]seen{{e.Time, e.Type, what}}, list...)
	return c.Set(ctx, "history", list[:min(len(list), keep)])
}

// --- command ----------------------------------------------------------------------

// servers answers `cairn extensions run org.cairn.example servers [text]`, in
// a process that does nothing else.
func servers(ctx context.Context, c *sdk.Cairn, args []string) (*protocol.View, error) {
	if len(args) > 1 {
		return nil, errors.New("one text at most: a part of the name")
	}
	list, err := c.Servers(ctx)
	if err != nil {
		return nil, err
	}
	rows := [][]string{}
	for _, s := range list {
		if len(args) == 0 || strings.Contains(s.Name, args[0]) {
			rows = append(rows, []string{s.Name, s.Ref})
		}
	}
	return &protocol.View{Blocks: []protocol.Block{{Type: "table", Columns: []string{"Serveur", "Référence"}, Rows: rows}}}, nil
}

// --- task and alert ---------------------------------------------------------------

// check warns once when too many servers are suspended, and once when it
// is over.
func (x *example) check(ctx context.Context, c *sdk.Cairn) error {
	if x.max == 0 {
		return nil
	}
	_, suspended, err := count(ctx, c)
	if err != nil {
		return err
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	var warned bool
	if _, err := c.Get(ctx, "warned", &warned); err != nil {
		return err
	}
	if over := suspended > x.max; over != warned {
		a := protocol.AlertParams{Title: fmt.Sprintf("%d serveurs suspendus", suspended), Lines: []string{fmt.Sprintf("Seuil : %d", x.max)}, Resolved: !over}
		if err := c.Alert(ctx, a); err != nil {
			return err
		}
		return c.Set(ctx, "warned", over)
	}
	return nil
}

func count(ctx context.Context, c *sdk.Cairn) (all []protocol.Server, suspended int, err error) {
	all, err = c.Servers(ctx)
	for _, s := range all {
		if s.Suspended {
			suspended++
		}
	}
	return all, suspended, err
}

// --- page and widget ----------------------------------------------------------------

func (x *example) page(ctx context.Context, c *sdk.Cairn, p protocol.PageParams) (*protocol.View, error) {
	switch p.Path {
	case "":
		return x.home(ctx, c, p)
	case "servers":
		return x.servers(ctx, c, p)
	case "history":
		return x.history(ctx, c, p)
	case "notes":
		return x.notes(ctx, c, p)
	case "permissions":
		return x.permissions(ctx, c, p)
	}
	return nil, sdk.ErrNotFound
}

func (x *example) home(ctx context.Context, c *sdk.Cairn, p protocol.PageParams) (*protocol.View, error) {
	servers, suspended, err := count(ctx, c)
	if err != nil {
		return nil, err
	}
	tone := "ok"
	if suspended > 0 {
		tone = "warn"
	}
	v := &protocol.View{Title: text(p.Lang, "Exemple"), Blocks: []protocol.Block{
		{Type: "text", Text: c.Config("greeting") + text(p.Lang, " ! Cette page vient d'une extension.")},
		{Type: "stats", Stats: []protocol.Stat{
			{Label: text(p.Lang, "Serveurs"), Value: strconv.Itoa(len(servers))},
			{Label: text(p.Lang, "Suspendus"), Value: strconv.Itoa(suspended), Tone: tone},
		}},
		{Type: "section", Text: text(p.Lang, "Rapport")},
		{Type: "form", Form: &protocol.Form{Name: "report", Button: text(p.Lang, "Lancer le rapport"), Fields: []protocol.Field{
			{Name: "which", Label: text(p.Lang, "Serveurs"), Type: protocol.FieldSelect, Required: true, Options: []protocol.Option{
				{Value: "all", Label: text(p.Lang, "Tous")}, {Value: "suspended", Label: text(p.Lang, "Suspendus")}}}}}},
	}}
	reports, err := c.Jobs(ctx)
	if err != nil {
		return nil, err
	}
	if len(reports) > 0 { // Cairn draws its state, its progress and its result
		v.Blocks = append(v.Blocks, protocol.Block{Type: "job", Job: reports[0].ID})
	}
	return v, nil
}

// servers gives every row: Cairn sorts, searches and cuts the table.
func (x *example) servers(ctx context.Context, c *sdk.Cairn, p protocol.PageParams) (*protocol.View, error) {
	list, err := c.Servers(ctx)
	if err != nil {
		return nil, err
	}
	running, suspended := text(p.Lang, "en service"), text(p.Lang, "suspendu")
	machines, err := c.Nodes(ctx)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, m := range machines {
		names[m.Ref] = m.Name
	}
	rows, nodes := [][]string{}, map[string][2]float64{}
	for _, s := range list {
		machine := cmp.Or(names[s.Ref[:strings.LastIndex(s.Ref, ":")+1]+s.NodeID], s.NodeID, "?")
		state, n := running, nodes[machine]
		if s.Suspended {
			state = suspended
			n[1]++
		} else {
			n[0]++
		}
		nodes[machine] = n
		rows = append(rows, []string{s.Name, s.Ref, state, strconv.Itoa(len(s.IPs))})
	}
	chart := &protocol.Chart{Kind: protocol.ChartBars, Title: text(p.Lang, "Serveurs par machine")}
	var on, off []float64
	for _, name := range slices.Sorted(maps.Keys(nodes))[:min(len(nodes), 30)] {
		chart.Labels = append(chart.Labels, name)
		on, off = append(on, nodes[name][0]), append(off, nodes[name][1])
	}
	chart.Series = []protocol.ChartSeries{{Name: running, Values: protocol.Values(on...)}, {Name: suspended, Values: protocol.Values(off...)}}
	v := &protocol.View{Title: text(p.Lang, "Serveurs"), Blocks: []protocol.Block{
		{Type: "table", Columns: []string{text(p.Lang, "Nom"), text(p.Lang, "Référence"), text(p.Lang, "État"), text(p.Lang, "Adresses")}, Rows: rows,
			Table: &protocol.TableOptions{Name: "servers", Sort: true, Search: true, PageSize: 20, Tones: map[string]string{running: "ok", suspended: "warn"}}},
	}}
	if len(chart.Labels) > 0 {
		v.Blocks = append(v.Blocks, protocol.Block{Type: "section", Text: text(p.Lang, "Machines")}, protocol.Block{Type: "chart", Chart: chart})
	}
	return v, nil
}

// --- a long work -----------------------------------------------------------------------

type reportArgs struct {
	Which string `json:"which"`
	Lang  string `json:"lang"`
}

// report goes through the servers one by one. It is seen and stopped in the
// operations of the console. It only reads, so it may be run again: the
// manifest says "resume".
func report(ctx context.Context, c *sdk.Cairn, j *sdk.Job) error {
	var a reportArgs
	if err := j.Decode(&a); err != nil {
		return err
	}
	servers, err := c.Servers(ctx)
	if err != nil {
		return err
	}
	found, addresses := 0, 0
	for i, s := range servers {
		if err := ctx.Err(); err != nil { // someone stopped it
			return err
		}
		if a.Which == "all" || s.Suspended {
			found, addresses = found+1, addresses+len(s.IPs)
		}
		j.Progress(ctx, i, len(servers))
	}
	j.Finish(ctx, len(servers), len(servers), text(a.Lang, "%d serveurs, %d adresses", found, addresses))
	return nil
}

// --- a second page, with a form ------------------------------------------------------

type note struct {
	About string `json:"about"`
	Text  string `json:"text"`
	Until string `json:"until,omitempty"`
}

func (x *example) notes(ctx context.Context, c *sdk.Cairn, p protocol.PageParams) (*protocol.View, error) {
	var list []note
	if _, err := c.Get(ctx, "notes", &list); err != nil {
		return nil, err
	}
	server, other := text(p.Lang, "Un serveur"), text(p.Lang, "Autre chose")
	rows := [][]string{}
	for _, n := range list {
		about := other
		if n.About == "server" {
			about = server
		}
		rows = append(rows, []string{about, n.Text, n.Until})
	}
	v := &protocol.View{Title: "Notes", Blocks: []protocol.Block{
		{Type: "form", Form: &protocol.Form{Name: "add", Button: text(p.Lang, "Ajouter la note"), Fields: []protocol.Field{
			{Name: "about", Label: text(p.Lang, "À propos de"), Type: protocol.FieldSelect, Required: true, Options: []protocol.Option{
				{Value: "server", Label: server}, {Value: "other", Label: other}}},
			{Name: "until", Label: text(p.Lang, "Valable jusqu'au"), Type: protocol.FieldDate},
			{Name: "text", Label: text(p.Lang, "Note"), Type: protocol.FieldTextarea, Required: true, Help: text(p.Lang, "Toute l'équipe la verra.")},
		}}},
		{Type: "heading", Text: text(p.Lang, "Notes de l'équipe")},
		{Type: "table", Columns: []string{text(p.Lang, "À propos de"), text(p.Lang, "Note"), text(p.Lang, "Jusqu'au")}, Rows: rows},
	}}
	if len(list) > 0 { // Cairn removes this form for who does not hold the right
		v.Blocks = append(v.Blocks, protocol.Block{Type: "form", Form: &protocol.Form{Name: "clear", Right: "clear_notes", Button: text(p.Lang, "Tout effacer"), Danger: true,
			Confirm: text(p.Lang, "Oui, effacer toutes les notes")}})
	}
	return v, nil
}

// form gets values that Cairn has checked against the fields above. What is
// particular to the extension is checked here.
func (x *example) form(ctx context.Context, c *sdk.Cairn, p protocol.FormParams) (*protocol.FormResult, error) {
	if p.Form == "clear" {
		x.mu.Lock()
		defer x.mu.Unlock()
		if err := c.Set(ctx, "notes", []note{}); err != nil {
			return nil, err
		}
		return &protocol.FormResult{Message: text(p.Lang, "Notes effacées.")}, nil
	}
	if p.Form == "report" {
		if _, err := c.StartJob(ctx, "report", p.Values["which"], reportArgs{p.Values["which"], p.Lang}); err != nil {
			return nil, err
		}
		return &protocol.FormResult{Message: text(p.Lang, "Rapport lancé. Il se suit dans Opérations.")}, nil
	}
	n := note{p.Values["about"], p.Values["text"], p.Values["until"]}
	if len(n.Text) < 3 {
		return &protocol.FormResult{Errors: map[string]string{"text": text(p.Lang, "Écris au moins trois lettres.")}}, nil
	}
	if err := x.addNote(ctx, c, n); err != nil {
		return nil, err
	}
	return &protocol.FormResult{Message: text(p.Lang, "Note ajoutée.")}, nil
}

// addNote keeps a note, then tells the extensions that listen to
// "org.cairn.example:note.added".
func (x *example) addNote(ctx context.Context, c *sdk.Cairn, n note) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	var list []note
	if _, err := c.Get(ctx, "notes", &list); err != nil {
		return err
	}
	list = append([]note{n}, list...)
	if err := c.Set(ctx, "notes", list[:min(len(list), keep)]); err != nil {
		return err
	}
	if err := c.Publish(ctx, "note.added", map[string]string{"about": n.About}); err != nil {
		c.Logf("note.added: %v", err) // the note is kept all the same
	}
	return nil
}

// webhook turns a message of another program, {"text": "..."}, into a note.
// An error would make that program send it again: useless for a bad message.
func (x *example) webhook(ctx context.Context, c *sdk.Cairn, p protocol.WebhookParams) error {
	var m struct{ Text string }
	if err := json.Unmarshal([]byte(p.Body), &m); err != nil || m.Text == "" {
		c.Logf("message without a text, ignored")
		return nil
	}
	return x.addNote(ctx, c, note{About: "other", Text: string([]rune(m.Text)[:min(len([]rune(m.Text)), 500)])})
}

func (x *example) history(ctx context.Context, c *sdk.Cairn, p protocol.PageParams) (*protocol.View, error) {
	var list []seen
	if _, err := c.Get(ctx, "history", &list); err != nil {
		return nil, err
	}
	v := &protocol.View{Title: text(p.Lang, "Événements reçus")}
	if len(list) == 0 {
		v.Blocks = []protocol.Block{{Type: "text", Text: text(p.Lang, "Rien depuis l'installation.")}}
		return v, nil
	}
	rows := [][]string{}
	for _, e := range list {
		rows = append(rows, []string{e.Time.Format("2006-01-02 15:04"), e.Type, e.What})
	}
	v.Blocks = []protocol.Block{{Type: "table", Columns: []string{text(p.Lang, "Date (UTC)"), text(p.Lang, "Événement"), text(p.Lang, "Quoi")}, Rows: rows}}
	return v, nil
}

// permissions shows that a refusal is an ordinary error, to handle.
func (x *example) permissions(ctx context.Context, c *sdk.Cairn, p protocol.PageParams) (*protocol.View, error) {
	_, err := c.Customers(ctx) // not in the manifest
	refused := protocol.Block{Type: "notice", Tone: "ok", Text: text(p.Lang, "Lire les clients a été refusé, comme prévu : cette extension ne l'a pas demandé.")}
	switch {
	case err == nil:
		return nil, errors.New("the customers were readable without the permission")
	case sdk.Code(err) != protocol.CodeForbidden:
		return nil, err
	}
	return &protocol.View{Title: text(p.Lang, "Mes permissions"), Blocks: []protocol.Block{
		{Type: "list", Items: c.Info.Permissions}, refused,
	}}, nil
}

func (x *example) widget(ctx context.Context, c *sdk.Cairn, p protocol.PageParams) (*protocol.View, error) {
	servers, suspended, err := count(ctx, c)
	if err != nil {
		return nil, err
	}
	if p.Widget == "neighbours" { // in ui.widgets: on the page of the server p.Target
		return neighbours(p, servers), nil
	}
	return &protocol.View{Blocks: []protocol.Block{{Type: "stats", Stats: []protocol.Stat{
		{Label: text(p.Lang, "Serveurs"), Value: strconv.Itoa(len(servers))},
		{Label: text(p.Lang, "Suspendus"), Value: strconv.Itoa(suspended)},
	}}}}, nil
}

func neighbours(p protocol.PageParams, servers []protocol.Server) *protocol.View {
	source := func(ref string) string { return ref[:strings.LastIndex(ref, ":")+1] }
	i := slices.IndexFunc(servers, func(s protocol.Server) bool { return s.Ref == p.Target })
	var names []string
	for _, s := range servers {
		if i >= 0 && s.Ref != p.Target && s.NodeID == servers[i].NodeID && source(s.Ref) == source(p.Target) && len(names) < 10 {
			names = append(names, s.Name)
		}
	}
	if len(names) == 0 {
		return &protocol.View{Blocks: []protocol.Block{{Type: "text", Text: text(p.Lang, "Aucun autre serveur.")}}}
	}
	return &protocol.View{Blocks: []protocol.Block{{Type: "list", Items: names}}}
}

// portalWidget is a block of the home page of the customer.
func portalWidget(_ context.Context, _ *sdk.Cairn, p protocol.PortalParams) (*protocol.View, error) {
	var next protocol.PortalService
	for _, s := range p.Customer.Services {
		if s.DueDate.After(time.Now()) && (next.DueDate.IsZero() || s.DueDate.Before(next.DueDate)) {
			next = s
		}
	}
	if next.DueDate.IsZero() {
		return &protocol.View{Blocks: []protocol.Block{{Type: "text", Text: text(p.Lang, "Aucune échéance à venir.")}}}, nil
	}
	return &protocol.View{Blocks: []protocol.Block{{Type: "stats", Stats: []protocol.Stat{{Label: next.Name, Value: next.DueDate.Format("2006-01-02")}}}}}, nil
}

// portal draws the page of one customer, in the customer portal. It runs in
// a process of its own, which only knows this customer.
func portal(ctx context.Context, c *sdk.Cairn, p protocol.PortalParams) (*protocol.View, error) {
	tr := texts.In(p.Lang)
	if p.Path == "contact" { // in ui.portal_pages
		return portalContact(ctx, c, p)
	}
	rows, soon := [][]string{}, 0
	for _, s := range p.Customer.Services {
		due, backup := "—", "—"
		if !s.DueDate.IsZero() {
			due = s.DueDate.Format("2006-01-02")
			if left := time.Until(s.DueDate); left > 0 && left < 30*24*time.Hour {
				soon++
			}
		}
		if !s.LastBackup.IsZero() {
			backup = s.LastBackup.Format("2006-01-02")
		}
		rows = append(rows, []string{s.Name, due, backup})
	}
	v := &protocol.View{Title: tr("Votre résumé"), Blocks: []protocol.Block{
		{Type: "stats", Stats: []protocol.Stat{
			{Label: tr("Services"), Value: strconv.Itoa(len(rows))},
			{Label: tr("Échéances dans les 30 jours"), Value: strconv.Itoa(soon)},
		}},
	}}
	if len(rows) > 0 {
		v.Blocks = append(v.Blocks, protocol.Block{Type: "table",
			Columns: []string{tr("Service"), tr("Échéance"), tr("Dernière sauvegarde")}, Rows: rows})
	}
	if err := restartForm(ctx, c, p, v); err != nil {
		return nil, err
	}
	return v, nil
}

// portalContact is the other page of the customer.
func portalContact(ctx context.Context, c *sdk.Cairn, p protocol.PortalParams) (*protocol.View, error) {
	tr := texts.In(p.Lang)
	v := &protocol.View{Title: tr("Vous joindre")}
	var n contact // of this customer: the page cannot read those of the others
	if _, err := c.Get(ctx, "contact", &n); err != nil {
		return nil, err
	}
	v.Blocks = append(v.Blocks,
		protocol.Block{Type: "form", Form: &protocol.Form{Name: "contact", Button: tr("Enregistrer"), Fields: []protocol.Field{
			{Name: "how", Label: tr("En cas d'incident, nous vous prévenons par"), Type: protocol.FieldSelect, Required: true, Value: n.How,
				Options: []protocol.Option{{Value: "email", Label: tr("E-mail")}, {Value: "phone", Label: tr("Téléphone")}}},
			{Name: "phone", Label: tr("Numéro de téléphone"), Type: protocol.FieldText, Value: n.Phone, Help: tr("Seulement si vous l'avez choisi.")},
		}}})
	return v, nil
}

// restartForm lets a customer ask for the restart of their server. Cairn, or
// a person of the team, does it: this program never can.
func restartForm(ctx context.Context, c *sdk.Cairn, p protocol.PortalParams, v *protocol.View) error {
	tr := texts.In(p.Lang)
	var servers []protocol.Option
	names := map[string]string{}
	for _, s := range p.Customer.Services {
		if s.Server != "" {
			servers = append(servers, protocol.Option{Value: s.ID, Label: s.Name})
			names[s.ID] = s.Name
		}
	}
	if len(servers) == 0 {
		return nil
	}
	v.Blocks = append(v.Blocks, protocol.Block{Type: "section", Text: tr("Redémarrer un serveur")})
	asked, err := c.Proposals(ctx) // of this customer only
	if err != nil {
		return err
	}
	if len(asked) > 0 {
		states := map[string]string{"open": tr("En attente de notre équipe"), "running": tr("En cours"), "done": tr("Fait"), "unknown": tr("Résultat à vérifier"),
			"failed": tr("Échec"), "refused": tr("Refusé"), "expired": tr("Sans réponse")}
		rows := [][]string{}
		for _, x := range asked[:min(len(asked), 5)] {
			rows = append(rows, []string{names[x.Target], x.CreatedAt.Format("2006-01-02 15:04"), states[x.State]})
		}
		v.Blocks = append(v.Blocks, protocol.Block{Type: "table", Columns: []string{tr("Service"), tr("Demandé le (UTC)"), tr("État")}, Rows: rows})
	}
	v.Blocks = append(v.Blocks, protocol.Block{Type: "form", Form: &protocol.Form{Name: "restart", Button: tr("Redémarrer"), Danger: true,
		Confirm: tr("J'ai compris : les personnes connectées à ce serveur seront coupées."),
		Fields:  []protocol.Field{{Name: "service", Label: tr("Serveur"), Type: protocol.FieldSelect, Required: true, Options: servers}}}})
	return nil
}

// contact is how a customer wants to be warned.
type contact struct {
	How   string `json:"how"`
	Phone string `json:"phone,omitempty"`
}

// portalForm runs in the process of one customer too. The page is drawn
// again right after, and the main program receives the event portal.form.
func portalForm(ctx context.Context, c *sdk.Cairn, p protocol.PortalFormParams) (*protocol.FormResult, error) {
	tr := texts.In(p.Lang)
	if p.Form == "restart" {
		got, err := c.Propose(ctx, protocol.ProposeParams{Action: protocol.ActionRestart, Target: p.Values["service"], Reason: tr("Demandé depuis l'espace client.")})
		switch {
		case sdk.Code(err) == protocol.CodeRateLimited:
			return &protocol.FormResult{Tone: "warn", Message: tr("Il vient d'être redémarré. Attendez cinq minutes.")}, nil
		case err != nil:
			return nil, err
		case got.State == "running":
			return &protocol.FormResult{Message: tr("Redémarrage lancé.")}, nil
		}
		return &protocol.FormResult{Message: tr("Demande envoyée à notre équipe.")}, nil
	}
	n := contact{How: p.Values["how"], Phone: p.Values["phone"]}
	if n.How == "phone" && n.Phone == "" {
		return &protocol.FormResult{Errors: map[string]string{"phone": tr("Donnez votre numéro.")}}, nil
	}
	if err := c.Set(ctx, "contact", n); err != nil {
		return nil, err
	}
	return &protocol.FormResult{Message: tr("C'est noté, merci.")}, nil
}

// --- API ------------------------------------------------------------------------------

// api answers GET /api/v1/extensions/org.cairn.example/data/summary.
func (x *example) api(ctx context.Context, c *sdk.Cairn, p protocol.APIParams) (any, error) {
	if p.Path != "summary" {
		return nil, sdk.ErrNotFound
	}
	servers, suspended, err := count(ctx, c)
	if err != nil {
		return nil, err
	}
	return map[string]int{"servers": len(servers), "suspended": suspended}, nil
}
