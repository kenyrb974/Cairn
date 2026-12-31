package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/assistant"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/drift"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/mask"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
)

// "Expliquer une panne": a person pastes a log or picks an object, reads
// the masked text that would leave Cairn, and only then sends it to the AI
// provider set by an administrator. The answer is a text on a page: no
// action comes from it.
//
// Requests stay in memory, for the account that made them, one hour at
// most. The audit log keeps who asked, about what and how much, never the
// text.
//
// Another page can link to assistantPath + "?objet=" + a reference
// ("pterodactyl:eu:12") or "source:" + the name of a source.

const (
	assistantPath     = "/assistant"
	assistantSettings = settingsHome + "/assistant"

	assistantTarget = "assistant" // in the audit log
	maxLogBytes     = 1 << 20
	explainTTL      = time.Hour
	explainsPerUser = 10
	explainsTotal   = 60 // a draft holds its log, up to 1 MB
	maxQuestion     = 2000
	sourceTarget    = "source:"
)

type explainState string

const (
	explainDraft   explainState = "draft"
	explainRunning explainState = "running"
	explainDone    explainState = "done"
	explainFailed  explainState = "failed"
)

// explain is one request. Its fields are read and written under explains.mu.
type explain struct {
	ID, Owner string
	Title     string // what it is about
	Target    string // reference of the object, may be empty
	Back      string // page it was asked from, may be empty
	State     explainState
	Created   time.Time
	Started   time.Time
	Took      time.Duration

	ask    assistant.Ask // not masked; forgotten once sent
	known  []mask.Known
	offers []offer  // what the model may pick, not masked
	extra  []string // words the person added
	Mask   *mask.Mask
	Prompt assistant.Prompt // exactly what is sent
	Cut    int              // lines of the log left out
	Config assistant.Config // where it goes, without the key
	Answer assistant.Answer
	Used   store.AIUse // what it cost, once ended
	Error  string
}

type explains struct {
	mu   sync.Mutex
	list []*explain // oldest first
}

// add keeps e and drops the oldest requests.
func (x *explains) add(e *explain, now time.Time) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.expire(now)
	x.list = append(x.list, e)
	own, total := 0, 0
	for i := len(x.list) - 1; i >= 0; i-- {
		total++
		if x.list[i].Owner == e.Owner {
			own++
		}
		if (x.list[i].Owner == e.Owner && own > explainsPerUser || total > explainsTotal) && x.list[i].State != explainRunning {
			x.list = slices.Delete(x.list, i, i+1)
		}
	}
}

func (x *explains) expire(now time.Time) {
	x.list = slices.DeleteFunc(x.list, func(e *explain) bool { return e.State != explainRunning && now.Sub(e.Created) > explainTTL })
}

// find returns the request of this account, nil for anybody else's.
// The caller holds mu.
func (x *explains) find(id, owner string, now time.Time) *explain {
	x.expire(now)
	for _, e := range x.list {
		if e.ID == id && e.Owner == owner {
			return e
		}
	}
	return nil
}

func (s *Server) assistantRoutes(mux *http.ServeMux) {
	const p = store.PermAssistant
	mux.HandleFunc("GET "+assistantPath, s.space(p, s.assistantHome))
	mux.HandleFunc("POST "+assistantPath, s.writerUpTo(maxLogBytes+maxFormBytes, p, s.assistantPrepare))
	mux.HandleFunc("GET "+assistantPath+"/{id}", s.writer(p, s.assistantShow))
	mux.HandleFunc("POST "+assistantPath+"/{id}/masquer", s.writer(p, s.assistantHide))
	mux.HandleFunc("POST "+assistantPath+"/{id}/envoyer", s.writer(p, s.assistantSend))
	mux.HandleFunc("POST "+assistantPath+"/{id}/effacer", s.writer(p, s.assistantForget))
}

// assistantConfig is nil while the assistant is off.
func (s *Server) assistantConfig() *assistant.Config {
	if s.Settings == nil {
		return nil
	}
	return s.Settings.State().Assistant
}

// canExplain: the assistant is on and this account may use it.
func (s *Server) canExplain(v *viewer) bool {
	return s.assistantConfig() != nil && v.CanWrite(store.PermAssistant)
}

// explainURL opens the assistant on the first object of a finding that the
// viewer may read.
func (ix *index) explainURL(f drift.Finding) string {
	if !ix.explain {
		return ""
	}
	for _, o := range []struct {
		ref  *core.SourceRef
		perm string
	}{{f.Service, store.PermCustomers}, {f.Server, store.PermInfra}, {f.Node, store.PermInfra}, {f.DNS, store.PermNetwork}} {
		if o.ref != nil && ix.who.CanRead(o.perm) {
			return assistantPath + "?objet=" + url.QueryEscape(o.ref.String())
		}
	}
	if f.Source != "" && ix.who.CanRead(store.PermSources) {
		return assistantPath + "?objet=" + url.QueryEscape(sourceTarget+f.Source)
	}
	return ""
}

// --- what Cairn knows -----------------------------------------------------------

func targetLabel(kind string) string {
	for _, k := range changeKinds {
		if k.kind == kind {
			return k.label
		}
	}
	return kind
}

type explainTarget struct {
	kind string
	object
}

// targetOf finds an object among those the viewer may read.
func (s *Server) targetOf(ix *index, ref string) (explainTarget, bool) {
	for _, k := range changeKinds {
		if !ix.who.CanRead(k.perm) {
			continue
		}
		for _, o := range s.objects(ix, k.kind) {
			if o.ref.String() == ref {
				return explainTarget{k.kind, o}, true
			}
		}
	}
	return explainTarget{}, false
}

func (t explainTarget) line() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s « %s »", targetLabel(t.kind), t.name)
	for _, f := range t.fields {
		if f.New != "" && f.Field != "Nom" {
			fmt.Fprintf(&b, " ; %s : %s", strings.ToLower(f.Field), f.New)
		}
	}
	return b.String()
}

// facts gathers what Cairn knows of an object, within what the viewer may
// read. ok is false when the object is not theirs to see.
func (s *Server) facts(ctx context.Context, ix *index, ref string) (title string, out []string, ok bool) {
	if name, isSource := strings.CutPrefix(ref, sourceTarget); isSource {
		if !ix.who.CanRead(store.PermSources) {
			return "", nil, false
		}
		i := slices.IndexFunc(ix.inv.Sources, func(x core.SourceInfo) bool { return x.Name == name })
		if i < 0 {
			return "", nil, false
		}
		src := ix.inv.Sources[i]
		title = "Système « " + name + " »"
		out = append(out, fmt.Sprintf("Système relié à Cairn : %s (%s), lu le %s", name, systemLabel(src.System), s.fmtTime(ix.inv.CollectedAt, "02/01/2006 15:04")))
		if src.OK {
			out = append(out, "Dernière lecture : réussie")
		} else if src.Unreachable {
			out = append(out, "Dernière lecture : ratée, le système ne répond pas")
		} else {
			out = append(out, "Dernière lecture : ratée, le système répond mais refuse")
		}
		for _, e := range ix.inv.Errors {
			if e.Source == name {
				out = append(out, "Erreur : "+e.Err)
			}
		}
		if ix.who.CanRead(store.PermIssues) {
			for _, f := range ix.drift.Findings {
				if f.Source == name {
					out = append(out, findingLine(f))
				}
			}
		}
		return title, out, true
	}

	t, found := s.targetOf(ix, ref)
	if !found {
		return "", nil, false
	}
	title = targetLabel(t.kind) + " « " + t.name + " »"
	out = append(out, fmt.Sprintf("Inventaire de Cairn du %s", s.fmtTime(ix.inv.CollectedAt, "02/01/2006 15:04")), t.line())

	// The service, the server and the node of the same chain.
	related := []explainTarget{t}
	add := func(ref string) {
		if r, ok := s.targetOf(ix, ref); ok && !slices.ContainsFunc(related, func(x explainTarget) bool { return x.ref == r.ref }) {
			related = append(related, r)
			out = append(out, r.line())
		}
	}
	server := ref
	if l, ok := ix.linkSvc[ref]; ok {
		server = l.Server.String()
		add(server)
	}
	if l, ok := ix.linkSrv[ref]; ok {
		add(l.Service.String())
	}
	node := ref
	if srv, ok := ix.servers[server]; ok {
		if n := ix.nodeOf(srv); n != nil {
			node = n.Ref.String()
			add(node)
		}
	}
	if n, ok := ix.nodes[node]; ok && ix.who.CanRead(store.PermInfra) {
		out = append(out, nodeLines(ix, n)...)
	}

	if ix.who.CanRead(store.PermIssues) {
		seen := map[string]bool{}
		for _, r := range related {
			for _, f := range ix.findings[r.ref.String()] {
				if l := findingLine(f); !seen[l] && len(seen) < 15 {
					seen[l] = true
					out = append(out, l)
				}
			}
		}
	}
	out = append(out, s.stopLines(ctx, ix, related)...)
	return title, append(out, s.recentChanges(ctx, ix, related)...), true
}

func findingLine(f drift.Finding) string {
	return fmt.Sprintf("Anomalie %s : %s (%s)", f.Code, ruleTextFR[f.Code], f.Message)
}

func nodeLines(ix *index, n core.Node) (out []string) {
	servers := 0
	for _, srv := range ix.inv.Servers {
		if x := ix.nodeOf(srv); x != nil && x.Ref == n.Ref {
			servers++
		}
	}
	out = append(out, fmt.Sprintf("Serveurs sur cette machine : %d", servers))
	if n.Maintenance {
		out = append(out, "Cette machine est en maintenance dans le panel")
	}
	if r := n.Resources; r != nil && r.MemoryTotal > 0 {
		out = append(out, fmt.Sprintf("Mémoire promise aux clients : %d Mio sur %d Mio ; disque : %d Mio sur %d Mio (promesses, pas l'usage réel)",
			r.MemorySold, r.MemoryTotal, r.DiskSold, r.DiskTotal))
	}
	// Same rule as D10: a panel node often runs in a VM of the same name.
	for _, vm := range ix.inv.VMs {
		if n.Name != "" && strings.EqualFold(vm.Name, n.Name) {
			out = append(out, fmt.Sprintf("VM du même nom sur l'hôte %s : %s", vm.NodeName, vmStatusLabel(vm.Status)))
		}
	}
	return out
}

// recentChanges compares with the inventory of the day before: what moved
// just before a failure often explains it.
func (s *Server) recentChanges(ctx context.Context, ix *index, about []explainTarget) []string {
	history, ok := s.Store.(store.InventoryHistory)
	if !ok || ix.inv.CollectedAt.IsZero() {
		return nil
	}
	old, err := history.InventoryAt(ctx, ix.inv.CollectedAt.AddDate(0, 0, -1))
	if err != nil || !old.CollectedAt.Before(ix.inv.CollectedAt) {
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			s.Logf("web: assistant: %v", err)
		}
		return nil
	}
	sources, _ := comparableSources(old, ix.inv)
	before := newIndex(old)
	since := s.fmtTime(old.CollectedAt, "02/01/2006 15:04")
	var out []string
	for _, t := range about {
		if !sources[t.ref.Instance] {
			continue
		}
		for _, c := range s.compare(before, ix, t.kind, sources) {
			if c.Ref != t.ref {
				continue
			}
			if c.What == changeAdded {
				out = append(out, fmt.Sprintf("Nouveau depuis le %s : %s « %s »", since, strings.ToLower(targetLabel(t.kind)), t.name))
			}
			for _, d := range c.Details {
				out = append(out, fmt.Sprintf("Changement depuis le %s, %s « %s » : %s, « %s » devient « %s »", since, strings.ToLower(targetLabel(t.kind)), t.name, strings.ToLower(d.Field), d.Old, d.New))
			}
		}
	}
	if len(out) == 0 {
		out = append(out, "Aucun changement vu par Cairn depuis le "+since)
	}
	return out
}

// knownNames lists the names of the inventory, which no pattern could find.
func knownNames(inv *core.Inventory) []mask.Known {
	var out []mask.Known
	seen := map[mask.Known]bool{}
	add := func(kind string, values ...string) {
		for _, v := range values {
			if k := (mask.Known{Kind: kind, Value: v}); v != "" && !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	for _, c := range inv.Customers {
		add(mask.KindCustomer, c.Name)
		for _, part := range strings.Fields(c.Name) {
			if utf8.RuneCountInString(part) >= 4 {
				add(mask.KindCustomer, part)
			}
		}
	}
	for _, x := range inv.Services {
		add(mask.KindServer, x.Name)
	}
	for _, x := range inv.Servers {
		add(mask.KindServer, x.Name)
	}
	for _, x := range inv.Nodes {
		add(mask.KindMachine, x.Name)
		add(mask.KindDomain, x.FQDN)
	}
	for _, x := range inv.VMs {
		add(mask.KindMachine, x.Name)
	}
	for _, x := range inv.Zones {
		add(mask.KindDomain, x.Name)
	}
	for _, x := range inv.Records {
		add(mask.KindDomain, x.Name)
	}
	for _, x := range inv.IPs {
		add(mask.KindDomain, x.Label)
	}
	for _, x := range inv.Tunnels {
		for _, r := range x.Routes {
			add(mask.KindDomain, r.Hostname)
		}
	}
	return out
}

// --- pages ----------------------------------------------------------------------

type explainLine struct {
	ID, Title string
	Object    bool // the title is an object, not what the person wrote
	State     explainState
	Created   time.Time
}

type assistantData struct {
	On       bool
	CanAsk   bool
	Provider string
	Self     bool // the provider's address is this machine
	Targets  []option
	Question string
	Log      string
	Error    string
	Recent   []explainLine
	Budget   aiBudget
}

func (s *Server) assistantHome(w http.ResponseWriter, r *http.Request) {
	s.renderAssistant(w, r, http.StatusOK, assistantData{}, r.URL.Query().Get("objet"))
}

func (s *Server) renderAssistant(w http.ResponseWriter, r *http.Request, status int, d assistantData, ref string) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	who := viewerOf(r)
	cfg := s.assistantConfig()
	d.On, d.CanAsk = cfg != nil, who.CanWrite(store.PermAssistant)
	if d.On {
		d.Provider, d.Self = providerName(*cfg), onThisMachine(*cfg)
		d.Targets = s.targets(ix, ref)
		var err error
		if d.Budget, err = s.aiBudget(r.Context(), *cfg); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	s.explains.mu.Lock()
	s.explains.expire(s.Now())
	for _, e := range slices.Backward(s.explains.list) {
		if e.Owner == who.Name() && !who.Anonymous {
			d.Recent = append(d.Recent, explainLine{e.ID, e.Title, e.Target != "" && e.Back == "", e.State, e.Created})
		}
	}
	s.explains.mu.Unlock()
	s.render(w, r, status, "assistant", view{Title: "Expliquer une panne", Nav: "assistant", Snapshot: snap, Data: d})
}

// targets offers the object the person came from, the systems that failed
// and the machines. The other objects have an "Expliquer" link.
func (s *Server) targets(ix *index, ref string) []option {
	out := []option{{Label: "Rien de précis : seulement ce que j'écris"}}
	add := func(ref2, label string) {
		if !slices.ContainsFunc(out, func(o option) bool { return o.Value == ref2 }) {
			out = append(out, option{Value: ref2, Label: label, Selected: ref2 == ref})
		}
	}
	if name, ok := strings.CutPrefix(ref, sourceTarget); ok {
		if ix.who.CanRead(store.PermSources) && slices.ContainsFunc(ix.inv.Sources, func(x core.SourceInfo) bool { return x.Name == name }) {
			add(ref, "Système « "+name+" »")
		}
	} else if t, ok := s.targetOf(ix, ref); ok {
		add(ref, targetLabel(t.kind)+" « "+t.name+" »")
	}
	if ix.who.CanRead(store.PermSources) {
		for _, x := range ix.inv.Sources {
			if !x.OK {
				add(sourceTarget+x.Name, "Système « "+x.Name+" »")
			}
		}
	}
	if ix.who.CanRead(store.PermInfra) {
		for _, n := range ix.inv.Nodes[:min(len(ix.inv.Nodes), 100)] {
			add(n.Ref.String(), "Node « "+firstNonEmpty(n.Name, n.FQDN, n.Ref.ID)+" »")
		}
	}
	return out
}

// assistantPrepare masks the text and shows it. Nothing is sent yet.
func (s *Server) assistantPrepare(w http.ResponseWriter, r *http.Request) {
	cfg := s.assistantConfig()
	if cfg == nil {
		http.Redirect(w, r, assistantPath, http.StatusSeeOther)
		return
	}
	ref := r.PostFormValue("objet")
	d := assistantData{Question: strings.TrimSpace(r.PostFormValue("question")), Log: r.PostFormValue("log")}
	refuse := func(msg string) {
		d.Error = msg
		s.renderAssistant(w, r, http.StatusUnprocessableEntity, d, ref)
	}
	if f, _, err := r.FormFile("fichier"); err == nil {
		raw, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			refuse("Le fichier n'a pas pu être lu.")
			return
		}
		if slices.Contains(raw, 0) {
			refuse("Ce fichier n'est pas un texte : envoie un journal en texte simple, décompressé.")
			return
		}
		d.Log = strings.TrimSpace(d.Log + "\n" + string(raw))
	}
	if utf8.RuneCountInString(d.Question) > maxQuestion {
		refuse("La question est trop longue : mets le journal dans le second champ.")
		return
	}
	if strings.TrimSpace(d.Question+d.Log+ref) == "" {
		refuse("Écris ce qui se passe, colle un journal, ou choisis de quoi il s'agit.")
		return
	}
	ix, _ := s.load(w, r)
	if ix == nil {
		return
	}
	e := &explain{ID: randomToken()[:20], Owner: viewerOf(r).Name(), State: explainDraft, Created: s.Now(), Target: ref, Config: *cfg}
	e.Config.Key = ""
	e.ask = assistant.Ask{Question: d.Question, English: s.langOf(r) == "en"}
	if ref != "" {
		title, facts, ok := s.facts(r.Context(), ix, ref)
		if !ok {
			ref = ""
			refuse("Cet objet n'est plus dans l'inventaire, ou ton rôle ne permet pas de le voir.")
			return
		}
		e.Title, e.ask.Context = title, facts
		books, err := s.runbooksFor(r, ix.codesOf([]string{ref}), d.Question)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		e.offers = s.offersFor(ix, []string{ref}, books)
	}
	if e.Title == "" {
		first, _, _ := strings.Cut(strings.TrimSpace(d.Question+"\n"+d.Log), "\n")
		e.Title = truncate(strings.TrimSpace(mask.Clean(first)), 80)
	}
	e.known = append(knownNames(ix.inv), mask.Learn(mask.Clean(d.Log))...)
	e.ask.Log = mask.Clean(strings.TrimSpace(d.Log))
	e.build()
	s.explains.add(e, s.Now())
	http.Redirect(w, r, assistantPath+"/"+e.ID, http.StatusSeeOther)
}

// build masks the request again from the start.
func (e *explain) build() {
	m := mask.New(e.known)
	for _, w := range e.extra {
		m.Add(mask.Known{Kind: mask.KindExtra, Value: w})
	}
	a := assistant.Ask{Question: m.Text(e.ask.Question), English: e.ask.English, Reply: e.ask.Reply, Review: e.ask.Review}
	for _, o := range e.offers {
		a.Actions = append(a.Actions, o.Key+" : "+o.Label+" « "+m.Text(o.Name)+" »")
	}
	for _, f := range e.ask.Context {
		a.Context = append(a.Context, "- "+m.Text(f))
	}
	// Masked whole, then shortened: a cut in the middle of a private key
	// would leave a half that nothing recognises.
	a.Log, e.Cut = assistant.Shorten(m.Text(e.ask.Log), e.Config.MaxChars)
	e.Mask, e.Prompt = m, a.Prompt()
}

type explainData struct {
	explain
	Provider string
	Self     bool
	Changed  bool // the provider was changed or turned off since
	Counts   []countLine
	Extra    string
	Size     int
	TookText string
	Picked   []pickedOffer
	Leak     string // why the text for customers cannot be published as it is
}

type countLine struct {
	Label string
	N     int
}

var maskLabels = map[string]string{
	mask.KindSecret: "Mots de passe, clés et jetons", mask.KindCustomer: "Noms de clients", mask.KindServer: "Noms de serveurs et de services",
	mask.KindMachine: "Noms de machines", mask.KindDomain: "Noms de domaine", mask.KindEmail: "Adresses e-mail", mask.KindIP: "Adresses IP",
	mask.KindPrivateIP: "Adresses IP privées", mask.KindMAC: "Adresses matérielles", mask.KindID: "Identifiants uniques",
	mask.KindUser: "Noms d'utilisateurs", mask.KindPlayer: "Noms de joueurs", mask.KindPhone: "Numéros de téléphone",
	mask.KindBank: "Comptes bancaires et cartes", mask.KindExtra: "Mots que tu as ajoutés", mask.KindChat: "Messages de discussion",
}

func (s *Server) assistantShow(w http.ResponseWriter, r *http.Request) {
	s.explains.mu.Lock()
	e := s.explains.find(r.PathValue("id"), viewerOf(r).Name(), s.Now())
	if e == nil {
		s.explains.mu.Unlock()
		s.notFound(w, r)
		return
	}
	d := explainData{explain: *e, Extra: strings.Join(e.extra, "\n"), Size: utf8.RuneCountInString(e.Prompt.System + e.Prompt.User)}
	for _, c := range e.Mask.Counts() {
		d.Counts = append(d.Counts, countLine{maskLabels[c.Kind], c.N})
	}
	s.explains.mu.Unlock()
	d.Picked = d.picked()
	d.Provider, d.Self = providerName(d.Config), onThisMachine(d.Config)
	cfg := s.assistantConfig()
	d.Changed = cfg == nil || !cfg.Same(d.Config)
	d.TookText = fmt.Sprintf("%d s", int(d.Took.Round(time.Second).Seconds()))
	if d.State == explainRunning {
		w.Header().Set("Refresh", "3") // no script: the page asks again
	}
	inv, snap, _ := s.loadInventory(r.Context())
	title := map[explainState]string{explainDraft: "Vérifier avant d'envoyer", explainRunning: "Réponse en cours", explainDone: "Explication proposée", explainFailed: "Pas d'explication"}[d.State]
	if rev := d.Answer.Review; rev != nil {
		title = "Bilan proposé"
		if err := leakError(inv, rev.Customers); err != nil {
			d.Leak = err.Error()
		}
	}
	s.render(w, r, http.StatusOK, "assistant_request", view{Title: title, Nav: "assistant", Snapshot: snap, Back: assistantPath,
		Crumbs: []crumb{{"Expliquer une panne", assistantPath}}, Data: d})
}

func (s *Server) assistantHide(w http.ResponseWriter, r *http.Request) {
	words := lines(r.PostFormValue("mots"))
	s.explains.mu.Lock()
	e := s.explains.find(r.PathValue("id"), viewerOf(r).Name(), s.Now())
	if e != nil && e.State == explainDraft {
		next := *e
		next.extra = words[:min(len(words), 100)]
		// A long log takes a while: the others must not wait for it.
		s.explains.mu.Unlock()
		next.build()
		s.explains.mu.Lock()
		if e = s.explains.find(next.ID, next.Owner, s.Now()); e != nil && e.State == explainDraft {
			*e = next
		}
	}
	s.explains.mu.Unlock()
	if e == nil {
		s.notFound(w, r)
		return
	}
	http.Redirect(w, r, assistantPath+"/"+e.ID, http.StatusSeeOther)
}

func (s *Server) assistantForget(w http.ResponseWriter, r *http.Request) {
	s.explains.mu.Lock()
	e := s.explains.find(r.PathValue("id"), viewerOf(r).Name(), s.Now())
	if e != nil {
		s.explains.list = slices.DeleteFunc(s.explains.list, func(x *explain) bool { return x == e })
	}
	s.explains.mu.Unlock()
	if e == nil {
		s.notFound(w, r)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Demande effacée de Cairn."})
	http.Redirect(w, r, assistantPath, http.StatusSeeOther)
}

// assistantSend sends exactly what was shown.
func (s *Server) assistantSend(w http.ResponseWriter, r *http.Request) {
	owner, id := viewerOf(r).Name(), r.PathValue("id")
	back := assistantPath + "/" + url.PathEscape(id)
	refuse := func(msg string) {
		s.notify(r, &flash{Tone: "error", Title: msg})
		http.Redirect(w, r, back, http.StatusSeeOther)
	}
	cfg := s.assistantConfig()
	s.explains.mu.Lock()
	defer s.explains.mu.Unlock() // also makes the daily count exact
	e := s.explains.find(id, owner, s.Now())
	switch {
	case e == nil:
		s.notFound(w, r)
		return
	case e.State != explainDraft: // sent twice
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	case cfg == nil || !cfg.Same(e.Config):
		refuse("L'assistant a été réglé autrement entre-temps : refais la demande.")
		return
	case slices.ContainsFunc(s.explains.list, func(x *explain) bool { return x.Owner == owner && x.State == explainRunning }):
		refuse("Une autre de tes demandes est en cours : attends sa réponse.")
		return
	}
	now := s.Now()
	y, mo, day := now.In(s.Loc).Date()
	events, err := s.Store.ListAudit(r.Context(), store.AuditFilter{Target: assistantTarget, Since: time.Date(y, mo, day, 0, 0, 0, 0, s.Loc)})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	sent := 0
	for _, ev := range events {
		if ev.Action == "assistant.ask" && ev.Step == store.StepIntent {
			sent++
		}
	}
	if sent >= cfg.Daily {
		refuse("Le nombre de demandes prévu pour aujourd'hui est atteint. Un administrateur peut le changer dans la configuration.")
		return
	}
	budget, err := s.aiBudget(r.Context(), *cfg)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// Counts what this request reads: a budget almost spent does not let a
	// long text through.
	if budget.Set() && budget.Used+assistant.Guess(e.Prompt.System+e.Prompt.User) > budget.Limit {
		refuse("Il ne reste pas assez de jetons dans le budget du mois pour cette demande. Un administrateur peut le changer dans la configuration.")
		return
	}
	use, err := s.startAIUse(r.Context(), *cfg, e.Prompt, owner, e.Target, false)
	if err != nil {
		s.fail(w, r, fmt.Errorf("journal de consommation indisponible, rien n'a été envoyé : %w", err))
		return
	}
	ev := store.AuditEvent{Time: now.UTC(), Actor: owner, Action: "assistant.ask", Target: assistantTarget, Step: store.StepIntent, OpID: randomToken()[:12],
		Detail: fmt.Sprintf("%s, %s, %d caractères %s", cfg.Provider, cfg.Model, utf8.RuneCountInString(e.Prompt.System+e.Prompt.User), e.Target)}
	if err := s.Store.AppendAudit(r.Context(), ev); err != nil {
		s.endAIUse(use, assistant.Reply{}, errNotSent)
		s.fail(w, r, fmt.Errorf("journal d'audit indisponible, rien n'a été envoyé : %w", err))
		return
	}
	e.State, e.Started = explainRunning, now
	e.ask, e.known = assistant.Ask{}, nil
	c, prompt := *cfg, e.Prompt
	s.background(func() { s.explainNow(e, c, prompt, ev, use) })
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// explainNow waits for the answer. Whatever happens, the request does not
// stay "running".
func (s *Server) explainNow(e *explain, cfg assistant.Config, prompt assistant.Prompt, ev store.AuditEvent, use store.AIUse) {
	base := s.Base
	if base == nil {
		base = context.Background()
	}
	started := time.Now()
	reply, failure := assistant.Reply{}, errors.New("interrupted")
	defer func() {
		shown := settings.ExplainAssistant(failure)
		use = s.endAIUse(use, reply, failure)
		s.explains.mu.Lock()
		e.Took, e.Used = time.Since(started), use
		if failure == nil {
			e.State, e.Answer = explainDone, assistant.Parse(reply.Text, e.Mask.Restore)
		} else {
			e.State, e.Error = explainFailed, shown.Error()
		}
		s.explains.mu.Unlock()
		ev.Time, ev.Step = s.Now().UTC(), store.StepDone
		if failure != nil {
			ev.Step, ev.Detail = store.StepFailed, shown.Error()
			s.logAssistant(failure)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.Store.AppendAudit(ctx, ev); err != nil {
			s.Logf("web: audit: %v", err)
		}
	}()
	reply, failure = s.Assistant.Ask(base, cfg, prompt)
}

// logAssistant leaves out the body of a refusal: it may repeat the request.
func (s *Server) logAssistant(err error) {
	var se *httpx.StatusError
	if errors.As(err, &se) {
		s.Logf("web: assistant: %s: HTTP %d", se.URL, se.Code)
		return
	}
	s.Logf("web: assistant: %v", err)
}
