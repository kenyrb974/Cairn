package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/action"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/store"
)

// Operator reaches the live sources. cairn web implements it with the
// adapters of cairn.json; tests use fakes.
type Operator interface {
	// Collect reads every source now (read-only).
	Collect(ctx context.Context) *core.Inventory
	// CollectServices reads only what links a service to its server, before
	// an action. It is not an inventory to save.
	CollectServices(ctx context.Context) *core.Inventory
	// Adapter returns the adapter of a source instance, for actions.
	Adapter(instance string) (any, bool)
	// PaymentSources are the billing sources that list paid invoices.
	PaymentSources() []finance.PaymentSource
}

// actionTimeout bounds an action. The browser leaving does not stop it:
// a write half done is worse than a slow page.
const actionTimeout = 110 * time.Second

// readTimeout: a page that only asks a panel for its state does not make a
// person wait longer.
const readTimeout = 12 * time.Second

func (s *Server) detached(r *http.Request) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), actionTimeout)
	if s.Base == nil {
		return ctx, cancel
	}
	stop := context.AfterFunc(s.Base, cancel)
	return ctx, func() { stop(); cancel() }
}

// background runs fn after the page was answered. Wait waits for it, and
// a panic in it does not stop Cairn.
func (s *Server) background(fn func()) {
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		defer func() {
			if v := recover(); v != nil {
				s.Logf("web: panic in the background: %v\n%s", v, debug.Stack())
			}
		}()
		fn()
	}()
}

// Wait returns when the work started by the pages is over, or with ctx.
// Call it after the HTTP server has stopped.
func (s *Server) Wait(ctx context.Context) {
	done := make(chan struct{})
	go func() { s.bg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

var errBusy = errors.New("une autre action est en cours, réessaie dans un instant")
var errNoOperator = errors.New("les sources ne sont pas joignables depuis cette console (lancée sans configuration)")

// --- suspend / unsuspend ---------------------------------------------------------

var opBySlug = map[string]action.Op{"suspendre": action.Suspend, "reactiver": action.Unsuspend}

func opSlug(op action.Op) string {
	if op == action.Suspend {
		return "suspendre"
	}
	return "reactiver"
}

// actionResult is the outcome of a suspend / unsuspend, for the console
// and the API.
type actionResult struct {
	Status string   `json:"status"` // done, billing_only, refused, failed
	Output []string `json:"output"`
	Error  string   `json:"error,omitempty"`
	err    error
	fresh  <-chan struct{} // closed once the stored inventory was read again; nil: nothing changed
}

// freshWait is how long a page waits for that before it says that it may
// show the state from before.
const freshWait = 4 * time.Second

// actionErrorFR explains an action error in French.
func actionErrorFR(err error) string {
	switch {
	case errors.Is(err, action.ErrSilent):
		return silentText
	case errors.Is(err, action.ErrNoService):
		return "Ce service n'est plus dans les sources."
	case errors.Is(err, action.ErrNoSafeLink):
		return "Pas de lien fiable entre ce service et un serveur : Cairn n'agit que sur un lien par correspondance, external_id ou extension de facturation."
	case errors.Is(err, action.ErrNotCapable):
		return "Cette source ne sait pas suspendre ou réactiver."
	case errors.Is(err, action.ErrNotRequired):
		return "Rien à faire : le service et le serveur sont déjà dans cet état."
	case errors.Is(err, action.ErrAborted):
		return "Confirmation incorrecte : rien n'a été fait."
	case errors.Is(err, action.ErrUnknownOutcome):
		return "Résultat inconnu : la source n'a pas répondu et son état n'a pas pu être relu. Vérifie-la avant de recommencer."
	case errors.Is(err, action.ErrInUse):
		return "Une copie, un export ou une autre opération est en cours sur ce serveur. Attends sa fin, ou arrête-la dans Opérations."
	case errors.Is(err, errBusy), errors.Is(err, errNoOperator):
		return err.Error()
	}
	return "Échec : " + err.Error()
}

func (s *Server) plan(ctx context.Context, op action.Op, ref string) (*action.Plan, error) {
	if s.Operator == nil {
		return nil, errNoOperator
	}
	inv := s.Operator.CollectServices(ctx)
	return action.NewPlan(inv, op, ref, s.adapter)
}

// runAction plans again from the live sources and runs. confirmServer is
// only used when panel is true (the caller holds the infra right).
func (s *Server) runAction(ctx context.Context, op action.Op, ref, actor, confirmService, confirmServer string, panel bool) actionResult {
	if !s.actionLock().TryLock() {
		return actionResult{Status: "refused", Error: errBusy.Error(), err: errBusy}
	}
	defer s.actionLock().Unlock()
	p, err := s.plan(ctx, op, ref)
	if err != nil {
		return actionResult{Status: "refused", Error: actionErrorFR(err), err: err}
	}
	answers := []string{strings.TrimSpace(confirmService), ""}
	if panel {
		answers[1] = strings.TrimSpace(confirmServer)
	}
	asked := 0
	var out bytes.Buffer
	runner := &action.Runner{
		Store: s.Store, Actor: actor, Out: &out, Now: func() time.Time { return s.Now().UTC() }, Settle: s.Settle, Take: s.take(),
		Confirm: func(_, expected string) bool {
			if asked >= len(answers) {
				return false
			}
			a := answers[asked]
			asked++
			return a != "" && a == expected
		},
	}
	err = runner.Run(ctx, p)
	res := actionResult{Output: lines(out.String()), err: err}
	switch {
	case err == nil:
		res.Status = "done"
	case errors.Is(err, action.ErrAborted) && asked >= 2:
		res.Status = "billing_only"
		res.Error = "La facturation est à jour, mais le panel n'a pas suivi et l'action directe sur le panel n'a pas été confirmée"
		if !panel {
			res.Error += " (elle demande le rôle Technicien)"
		}
		res.Error += "."
	case errors.Is(err, action.ErrAborted), errors.Is(err, action.ErrInUse):
		res.Status = "refused"
		res.Error = actionErrorFR(err)
	default:
		res.Status = "failed"
		res.Error = actionErrorFR(err)
	}
	if res.Status == "failed" || res.Status == "billing_only" {
		s.background(func() { s.Alerts.ActionFailed(context.WithoutCancel(ctx), actor, string(op), ref, res.Error) })
	}
	if asked >= 1 && res.Status != "refused" {
		fresh := make(chan struct{})
		res.fresh = fresh
		s.background(func() {
			defer close(fresh)
			s.refreshQuietly() // the stored inventory shows the new state
		})
	}
	return res
}

func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

type actionPage struct {
	Op       action.Op
	Slug     string
	Verb     string
	Ref      string
	Plan     *action.Plan
	Problem  string
	CanPanel bool
	Settle   string
	Proposal *proposalRow
}

func (s *Server) actionPlan(w http.ResponseWriter, r *http.Request) {
	op, ok := opBySlug[r.PathValue("op")]
	if !ok {
		s.notFound(w, r)
		return
	}
	ref := r.PathValue("ref")
	_, snap, _ := s.loadInventory(r.Context())
	d := actionPage{Op: op, Slug: opSlug(op), Ref: ref, CanPanel: viewerOf(r).CanWrite(store.PermInfra),
		Verb: map[action.Op]string{action.Suspend: "Suspendre", action.Unsuspend: "Réactiver"}[op]}
	ctx, cancel := context.WithTimeout(r.Context(), actionTimeout)
	defer cancel()
	var err error
	if d.Proposal, err = s.proposal(r, r.URL.Query().Get(proposalField), proposalOps[op], ref); err != nil {
		s.notify(r, &flash{Tone: "warn", Title: errProposalGone.Error()})
		http.Redirect(w, r, proposalsPath, http.StatusSeeOther)
		return
	}
	p, err := s.plan(ctx, op, ref)
	if err != nil {
		d.Problem = actionErrorFR(err)
	}
	d.Plan = p
	status := http.StatusOK
	if err != nil {
		status = http.StatusConflict
	}
	s.render(w, r, status, "action", view{Title: d.Verb + " un service", Nav: "services", Snapshot: snap,
		Crumbs: []crumb{{"Services", "/facturation/services"}, {ref, "/facturation/services/" + url.PathEscape(ref)}}, Data: d})
}

func (s *Server) actionRun(w http.ResponseWriter, r *http.Request) {
	op, ok := opBySlug[r.PathValue("op")]
	if !ok {
		s.notFound(w, r)
		return
	}
	ref := r.PathValue("ref")
	v := viewerOf(r)
	ctx, cancel := s.detached(r)
	defer cancel()
	prop, err := s.proposal(r, r.PostFormValue(proposalField), proposalOps[op], ref)
	if err != nil {
		s.notify(r, &flash{Tone: "warn", Title: errProposalGone.Error()})
		http.Redirect(w, r, proposalsPath, http.StatusSeeOther)
		return
	}
	res := s.runAction(ctx, op, ref, v.Name(), r.PostFormValue("confirm_service"), r.PostFormValue("confirm_server"), v.CanWrite(store.PermInfra))
	f := &flash{Lines: res.Output}
	verb := map[action.Op]string{action.Suspend: "Suspension", action.Unsuspend: "Réactivation"}[op]
	switch res.Status {
	case "done":
		f.Tone, f.Title = "ok", verb+" terminée et vérifiée."
	case "billing_only":
		f.Tone, f.Title = "warn", res.Error
	default:
		f.Tone, f.Title = "error", res.Error
	}
	if res.fresh != nil {
		select {
		case <-res.fresh:
		case <-time.After(freshWait):
			f.Lines = append(f.Lines, "Cairn relit tes systèmes en ce moment : cette page peut encore montrer l'état d'avant.")
		}
	}
	s.notify(r, f)
	if res.Status != "refused" {
		state := store.ProposalFailed
		if res.Status == "done" {
			state = store.ProposalDone
		}
		s.settle(ctx, prop, v.Name(), state)
	}
	if res.Status == "refused" && errors.Is(res.err, action.ErrAborted) {
		http.Redirect(w, r, "/facturation/services/"+url.PathEscape(ref)+"/"+opSlug(op)+prop.query(), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/facturation/services/"+url.PathEscape(ref), http.StatusSeeOther)
}

// refreshQuietly saves a fresh inventory after an action, if no other
// action holds the sources.
func (s *Server) refreshQuietly() {
	if s.Operator == nil {
		return
	}
	base := s.Base
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithTimeout(base, actionTimeout)
	defer cancel()
	inv := s.Operator.Collect(ctx)
	if err := s.Store.SaveInventory(ctx, inv); err != nil {
		s.Logf("web: inventaire après action : %v", err)
		return
	}
	s.Alerts.Inventory(ctx, inv)
}

// --- inventory refresh --------------------------------------------------------------

func (s *Server) refreshInventory(ctx context.Context, actor string) (*core.Inventory, error) {
	if s.Operator == nil {
		return nil, errNoOperator
	}
	if !s.actionLock().TryLock() {
		return nil, errBusy
	}
	defer s.actionLock().Unlock()
	inv := s.Operator.Collect(ctx)
	if err := s.Store.SaveInventory(ctx, inv); err != nil {
		s.auditEvent(ctx, actor, "inventory.refresh", "inventory", store.StepFailed, err.Error())
		s.background(func() {
			s.Alerts.ActionFailed(context.WithoutCancel(ctx), actor, "inventory.refresh", "inventory", err.Error())
		})
		return nil, err
	}
	s.auditEvent(ctx, actor, "inventory.refresh", "inventory", store.StepDone,
		fmt.Sprintf("%d services, %d serveurs, %d source(s) en erreur", len(inv.Services), len(inv.Servers), len(inv.Errors)))
	s.background(func() { s.Alerts.Inventory(context.WithoutCancel(ctx), inv) })
	return inv, nil
}

func (s *Server) refresh(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.detached(r)
	defer cancel()
	inv, err := s.refreshInventory(ctx, viewerOf(r).Name())
	if err != nil {
		s.notify(r, &flash{Tone: "error", Title: "Actualisation impossible : " + err.Error()})
	} else {
		f := &flash{Tone: "ok", Title: "Inventaire actualisé.", Lines: []string{
			fmt.Sprintf("%s services, %s serveurs, %s nodes.", num(len(inv.Services)), num(len(inv.Servers)), num(len(inv.Nodes)))}}
		if len(inv.Errors) > 0 {
			f.Tone = "warn"
			for _, e := range inv.Errors {
				f.Lines = append(f.Lines, "Source en erreur : "+e.Source+" : "+e.Err)
			}
		}
		s.notify(r, f)
	}
	http.Redirect(w, r, safeNext(r.PostFormValue("back")), http.StatusSeeOther)
}

// --- receipts book -------------------------------------------------------------------

// entryInput is a new receipt or purchase, from a form or the API.
type entryInput struct {
	Kind      string `json:"kind"`   // receipt, purchase or levy (URSSAF, taxes)
	Date      string `json:"date"`   // AAAA-MM-JJ, day of payment
	Amount    string `json:"amount"` // euros, "12.50" or "12,50"; negative for a refund
	Party     string `json:"party"`  // client or supplier
	Method    string `json:"method"` // card, transfer, paypal, cash, cheque...
	Reference string `json:"reference"`
	Node      string `json:"node,omitempty"`
	Category  string `json:"category,omitempty"`
	Account   string `json:"account,omitempty"` // carte ou compte utilisé
	Note      string `json:"note,omitempty"`
	Bank      string `json:"-"` // bank line it comes from
}

func (in entryInput) entry(s *Server, settings *finance.Settings) (finance.Entry, error) {
	kind := finance.Kind(in.Kind)
	if kind != finance.Receipt && kind != finance.Purchase && kind != finance.Levy {
		return finance.Entry{}, errors.New("le registre doit être receipt (recettes), purchase (achats) ou levy (cotisations et impôts)")
	}
	d, err := time.Parse("2006-01-02", strings.TrimSpace(in.Date))
	if err != nil {
		return finance.Entry{}, errors.New("date invalide : AAAA-MM-JJ")
	}
	today := s.Now().In(s.Loc)
	if d.After(time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)) {
		return finance.Entry{}, errors.New("la date d'encaissement ne peut pas être dans le futur")
	}
	amt, err := finance.ParseEUR(strings.TrimSpace(in.Amount))
	if err != nil || amt == 0 {
		return finance.Entry{}, errors.New("montant invalide, ex. 12,50")
	}
	for name, v := range map[string]string{"client ou fournisseur": in.Party, "moyen de paiement": in.Method, "référence": in.Reference} {
		if strings.TrimSpace(v) == "" {
			return finance.Entry{}, errors.New(name + " obligatoire")
		}
	}
	for _, v := range []string{in.Party, in.Method, in.Reference, in.Node, in.Category, in.Account} {
		if utf8.RuneCountInString(v) > 200 {
			return finance.Entry{}, errors.New("un champ dépasse 200 caractères")
		}
	}
	if utf8.RuneCountInString(in.Note) > 1000 {
		return finance.Entry{}, errors.New("la note dépasse 1000 caractères")
	}
	if in.Node != "" {
		if settings == nil || !slices.ContainsFunc(settings.Nodes, func(n finance.NodeCost) bool { return n.Name == in.Node }) {
			return finance.Entry{}, fmt.Errorf("machine %q absente de la configuration des finances", in.Node)
		}
	}
	return finance.Entry{Kind: kind, Date: finance.Date{Time: d}, Amount: amt, Party: strings.TrimSpace(in.Party),
		Method: strings.TrimSpace(in.Method), Reference: strings.TrimSpace(in.Reference), Source: "manual",
		Node: in.Node, Category: strings.TrimSpace(in.Category), Account: strings.TrimSpace(in.Account), Note: strings.TrimSpace(in.Note)}, nil
}

func (s *Server) ledgerFor(actor string) (*finance.Ledger, error) {
	ls, ok := s.ledgerStore()
	if !ok {
		return nil, errors.New("le stockage configuré ne contient pas de livre de recettes")
	}
	return &finance.Ledger{Store: ls, Now: s.Now, Actor: actor}, nil
}

func (s *Server) appendEntry(ctx context.Context, actor string, in entryInput) (finance.Entry, error) {
	settings, err := s.settings()
	if err != nil {
		return finance.Entry{}, fmt.Errorf("configuration des finances : %w", err)
	}
	e, err := in.entry(s, settings)
	if err != nil {
		return e, err
	}
	l, err := s.ledgerFor(actor)
	if err != nil {
		return e, err
	}
	if in.Bank != "" {
		n, err := s.checkBank(ctx, in.Bank)
		if err != nil {
			return e, err
		}
		// The store refuses the same pair twice: a double click writes once.
		e.Bank, e.Source, e.ExternalID = in.Bank, "bank", fmt.Sprintf("%s#%d", in.Bank, n)
	}
	e, err = l.Append(ctx, e)
	if err != nil {
		s.auditEvent(ctx, actor, "finance.add", "ledger", store.StepFailed, err.Error())
		return e, err
	}
	s.auditEvent(ctx, actor, "finance.add", "ledger:"+strconv.FormatInt(e.Seq, 10), store.StepDone,
		fmt.Sprintf("%s %s %s", e.Kind, e.Amount.Decimal(), e.Reference))
	return e, nil
}

func (s *Server) cancelLedgerEntry(ctx context.Context, actor string, seq int64, reason, confirm string) (finance.Entry, error) {
	if strings.TrimSpace(reason) == "" || utf8.RuneCountInString(reason) > 500 {
		return finance.Entry{}, errors.New("motif obligatoire (500 caractères au plus)")
	}
	if strings.TrimSpace(confirm) != strconv.FormatInt(seq, 10) {
		return finance.Entry{}, action.ErrAborted
	}
	l, err := s.ledgerFor(actor)
	if err != nil {
		return finance.Entry{}, err
	}
	target := "ledger:" + strconv.FormatInt(seq, 10)
	e, err := l.Cancel(ctx, seq, strings.TrimSpace(reason))
	if err != nil {
		s.auditEvent(ctx, actor, "finance.cancel", target, store.StepFailed, err.Error())
		return e, ledgerProblem(err)
	}
	s.auditEvent(ctx, actor, "finance.cancel", target, store.StepDone, fmt.Sprintf("écriture d'annulation n°%d", e.Seq))
	return e, nil
}

type entryFormData struct {
	In      entryInput
	Error   string
	Nodes   []string
	Methods [][2]string
	Today   string
	// Accounts suggests the cards and accounts already used.
	Accounts []string
}

var formMethods = [][2]string{{"card", "Carte"}, {"transfer", "Virement"}, {"paypal", "PayPal"}, {"sepa", "Prélèvement SEPA"}, {"cash", "Espèces"}, {"cheque", "Chèque"}}

func (s *Server) entryFormView(r *http.Request, in entryInput, problem string) view {
	d := entryFormData{In: in, Error: problem, Methods: formMethods, Today: s.Now().In(s.Loc).Format("2006-01-02"), Accounts: s.accounts(r.Context())}
	if settings, err := s.settings(); err == nil && settings != nil {
		for _, n := range settings.Nodes {
			d.Nodes = append(d.Nodes, n.Name)
		}
	}
	title := "Nouvelle recette"
	if in.Kind == string(finance.Purchase) {
		title = "Nouvel achat"
	}
	_, snap, _ := s.loadInventory(r.Context())
	return view{Title: title, Nav: "ledger", Snapshot: snap, Crumbs: []crumb{{"Recettes et achats", "/facturation/livre"}}, Data: d}
}

func (s *Server) entryForm(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	if kind != string(finance.Purchase) {
		kind = string(finance.Receipt)
	}
	in := entryInput{Kind: kind, Date: s.Now().In(s.Loc).Format("2006-01-02")}
	if t, err := s.bankTx(r.Context(), r.URL.Query().Get("banque")); err == nil {
		in = entryFromBank(t)
	}
	s.render(w, r, http.StatusOK, "entry", s.entryFormView(r, in, ""))
}

func (s *Server) entryAdd(w http.ResponseWriter, r *http.Request) {
	in := entryInput{}
	for k, p := range map[string]*string{"kind": &in.Kind, "date": &in.Date, "amount": &in.Amount, "party": &in.Party, "method": &in.Method,
		"reference": &in.Reference, "node": &in.Node, "category": &in.Category, "account": &in.Account, "note": &in.Note, "banque": &in.Bank} {
		*p = r.PostFormValue(k)
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	e, err := s.appendEntry(ctx, viewerOf(r).Name(), in)
	if err != nil {
		s.render(w, r, http.StatusUnprocessableEntity, "entry", s.entryFormView(r, in, err.Error()))
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: fmt.Sprintf("Écriture n°%d inscrite : %s, %s, %s.", e.Seq, e.Date.Format("02/01/2006"), e.Party, e.Amount)})
	back := "/facturation/livre"
	if e.Bank != "" {
		back = "/facturation/banque"
	} else if e.Kind != finance.Receipt {
		back += "?kind=" + string(e.Kind)
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

type cancelFormData struct {
	Entry finance.Entry
	Error string
}

func (s *Server) findEntry(r *http.Request) (finance.Entry, bool) {
	seq, err := strconv.ParseInt(r.PathValue("seq"), 10, 64)
	ls, ok := s.ledgerStore()
	if err != nil || !ok {
		return finance.Entry{}, false
	}
	all, err := ls.Entries(r.Context(), finance.EntryFilter{})
	if err != nil {
		return finance.Entry{}, false
	}
	for _, e := range all {
		if e.Seq == seq {
			return e, true
		}
	}
	return finance.Entry{}, false
}

func (s *Server) cancelView(r *http.Request, e finance.Entry, problem string) view {
	_, snap, _ := s.loadInventory(r.Context())
	return view{Title: fmt.Sprintf("Annuler l'écriture n°%d", e.Seq), Nav: "ledger", Snapshot: snap,
		Crumbs: []crumb{{"Recettes et achats", "/facturation/livre"}}, Data: cancelFormData{Entry: e, Error: problem}}
}

func (s *Server) cancelForm(w http.ResponseWriter, r *http.Request) {
	e, ok := s.findEntry(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	s.render(w, r, http.StatusOK, "cancel", s.cancelView(r, e, ""))
}

func (s *Server) cancelEntry(w http.ResponseWriter, r *http.Request) {
	e, ok := s.findEntry(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	c, err := s.cancelLedgerEntry(ctx, viewerOf(r).Name(), e.Seq, r.PostFormValue("reason"), r.PostFormValue("confirm"))
	if err != nil {
		msg := err.Error()
		if errors.Is(err, action.ErrAborted) {
			msg = "Le numéro retapé ne correspond pas : rien n'a été fait."
		}
		s.render(w, r, http.StatusUnprocessableEntity, "cancel", s.cancelView(r, e, msg))
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: fmt.Sprintf("Écriture n°%d inscrite : elle annule le n°%d (%s).", c.Seq, e.Seq, c.Amount)})
	back := "/facturation/livre"
	if e.Kind != finance.Receipt {
		back += "?kind=" + string(e.Kind)
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// --- payment import --------------------------------------------------------------------

type syncOut struct {
	Source   string `json:"source"`
	Added    int    `json:"added"`
	Skipped  int    `json:"skipped"`
	Zero     int    `json:"zero"`    // free invoices, no receipt written
	Foreign  int    `json:"foreign"` // in another currency than the euro, left out
	Credit   int    `json:"credit"`  // paid with the credit of the customer, left out
	Unplaced int    `json:"unplaced"`
	Error    string `json:"error,omitempty"`
	// UnpaidError: the payments were read, but not the unpaid invoices.
	UnpaidError string `json:"unpaid_error,omitempty"`
}

// paymentSources are the billing systems of today. What was left to pay in one
// that is gone is forgotten.
func (s *Server) paymentSources(ctx context.Context) []finance.PaymentSource {
	sources := s.Operator.PaymentSources()
	if bs, ok := s.billStore(); ok {
		if err := finance.ForgetGone(ctx, bs, sources); err != nil {
			s.Logf("impayés d'une facturation retirée : %v", err)
		}
	}
	return sources
}

func (s *Server) importPayments(ctx context.Context, actor string) ([]syncOut, error) {
	if s.Operator == nil {
		return nil, errNoOperator
	}
	sources := s.paymentSources(ctx)
	if len(sources) == 0 {
		return nil, errors.New("aucune source de facturation : relie ClientXCMS ou WHMCS, ou une extension qui apporte ses factures")
	}
	settings, err := s.settings()
	if err != nil {
		return nil, fmt.Errorf("configuration des finances : %w", err)
	}
	if settings == nil {
		settings = &finance.Settings{}
	}
	l, err := s.ledgerFor(actor)
	if err != nil {
		return nil, err
	}
	if !s.actionLock().TryLock() {
		return nil, errBusy
	}
	defer s.actionLock().Unlock()
	inv := s.Operator.Collect(ctx) // to place payments on nodes and offers
	unpaid := map[string]error{}
	var out []syncOut
	var results []finance.SyncResult
	for _, src := range sources {
		results = append(results, s.importFrom(ctx, actor, l, src, inv, settings, func(int, int) {}))
	}
	if bs, ok := s.billStore(); ok {
		unpaid = finance.SyncUnpaid(ctx, bs, sources, s.Now(), s.Loc)
	}
	for _, r := range results {
		o := syncOut{Source: r.Source, Added: r.Added, Skipped: r.Skipped, Zero: r.Zero, Foreign: r.Foreign, Credit: r.Credit, Unplaced: r.Unplaced}
		if err := unpaid[r.Source]; err != nil {
			o.UnpaidError = err.Error()
		}
		if r.Err != nil {
			o.Error = r.Err.Error()
		}
		out = append(out, o)
	}
	return out, nil
}

// importFrom reads the payments of one source, and logs the result.
func (s *Server) importFrom(ctx context.Context, actor string, l *finance.Ledger, src finance.PaymentSource, inv *core.Inventory, settings *finance.Settings, seen func(done, total int)) finance.SyncResult {
	r := finance.SyncFollowed(ctx, l, []finance.PaymentSource{src}, inv, settings, time.Time{}, s.Loc, seen)[0]
	step, problem := store.StepDone, ""
	if r.Err != nil {
		step, problem = store.StepFailed, r.Err.Error()
		if !errors.Is(context.Cause(ctx), jobs.ErrCanceled) {
			s.background(func() {
				s.Alerts.ActionFailed(context.WithoutCancel(ctx), actor, "finance.sync", r.Source, problem)
			})
		}
	}
	s.auditEvent(ctx, actor, "finance.sync", r.Source, step, fmt.Sprintf("%d ajoutées, %d déjà inscrites %s", r.Added, r.Skipped, problem))
	return r
}

func (s *Server) syncPayments(w http.ResponseWriter, r *http.Request) {
	if s.Jobs != nil {
		s.startJob(w, r, jobImport)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	res, err := s.importPayments(ctx, viewerOf(r).Name())
	if err != nil {
		s.notify(r, &flash{Tone: "error", Title: "Import impossible : " + err.Error()})
	} else {
		f := &flash{Tone: "ok", Title: "Paiements importés."}
		for _, o := range res {
			l := fmt.Sprintf("%s : %d ajoutée(s), %d déjà inscrite(s), %d sans machine identifiée", o.Source, o.Added, o.Skipped, o.Unplaced)
			if o.Zero > 0 {
				f.Lines = append(f.Lines, fmt.Sprintf("%s : %d facture(s) à 0 € ignorée(s)", o.Source, o.Zero))
			}
			if o.Foreign > 0 {
				f.Tone = "warn"
				f.Lines = append(f.Lines, fmt.Sprintf("%s : %d facture(s) dans une autre monnaie que l'euro, à inscrire à la main", o.Source, o.Foreign))
			}
			if o.Credit > 0 {
				f.Lines = append(f.Lines, fmt.Sprintf("%s : %d payée(s) avec le solde du client, non inscrite(s) : l'argent est entré avec le dépôt", o.Source, o.Credit))
			}
			if o.Error != "" {
				f.Tone = "warn"
				l += " ; erreur : " + o.Error
			}
			f.Lines = append(f.Lines, l)
			if o.UnpaidError != "" {
				f.Tone = "warn"
				f.Lines = append(f.Lines, "Impayés non lus : "+o.UnpaidError)
			}
		}
		s.notify(r, f)
	}
	back := "/facturation/livre"
	if p := r.PostFormValue("back"); p == "/facturation/impayes" || p == invoicesPath {
		back = p
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

const silentText = "Son système n'a pas répondu à la dernière lecture : ce que Cairn affiche date d'avant, et il n'agit pas dessus. Actualise l'inventaire quand ce système répond de nouveau."

// missingText says why a server cannot be used: it is gone, or its panel is
// silent and only its last known state is shown.
func missingText(inv *core.Inventory, refs ...string) string {
	for _, s := range inv.Known().Servers {
		if ref := s.Ref.String(); slices.Contains(refs, ref) && !slices.ContainsFunc(inv.Servers, func(x core.Server) bool { return x.Ref == s.Ref }) {
			return silentText
		}
	}
	return "Ce serveur n'est plus dans l'inventaire."
}
