package web

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
)

// Bills to pay, customers' unpaid invoices, and what was paid with what.
// Cairn records payments; it never sends money.

func (s *Server) billRoutes(mux *http.ServeMux) {
	const fin = store.PermFinance
	mux.HandleFunc("GET /facturation/a-payer", s.space(fin, s.payables))
	mux.HandleFunc("GET /facturation/impayes", s.space(fin, s.debtors))
	mux.HandleFunc("GET /facturation/reglements", s.space(fin, s.settlements))
	mux.HandleFunc("GET /facturation/echeances/nouvelle", s.writer(fin, s.billForm))
	mux.HandleFunc("POST /facturation/echeances/nouvelle", s.writer(fin, s.billAdd))
	mux.HandleFunc("GET /facturation/echeances/{key}", s.writer(fin, s.dueForm))
	mux.HandleFunc("POST /facturation/echeances/{key}/payer", s.writer(fin, s.duePay))
	mux.HandleFunc("POST /facturation/echeances/{key}/classer", s.writer(fin, s.dueSkip))
	mux.HandleFunc("POST /facturation/echeances/{key}/rouvrir", s.writer(fin, s.dueReopen))
	mux.HandleFunc("POST /facturation/echeances/{key}/arreter", s.writer(fin, s.billClose))
}

func (s *Server) billStore() (finance.BillStore, bool) {
	st, ok := s.Store.(finance.BillStore)
	return st, ok
}

func (s *Server) today() finance.Date { return finance.DayIn(s.Now(), s.Loc) }

var errNoBillStore = errors.New("le stockage configuré ne gère pas les échéances : il faut MongoDB")

// dueSet is everything the pages about deadlines read.
type dueSet struct {
	Dues     []finance.Due
	Entries  []finance.Entry
	Settings *finance.Settings // nil without finance.json
	Problem  string            // finance.json is invalid
}

func (s *Server) loadDues(ctx context.Context) (*dueSet, error) {
	bs, ok := s.billStore()
	ls, ok2 := s.ledgerStore()
	if !ok || !ok2 {
		return nil, errNoBillStore
	}
	d := &dueSet{}
	var err error
	if d.Settings, err = s.settings(); err != nil {
		d.Problem, d.Settings = err.Error(), nil
	}
	if d.Entries, err = ls.Entries(ctx, finance.EntryFilter{}); err != nil {
		return nil, err
	}
	bills, err := bs.Bills(ctx)
	if err != nil {
		return nil, err
	}
	skips, err := bs.Skips(ctx)
	if err != nil {
		return nil, err
	}
	d.Dues = finance.BuildDues(bills, skips, d.Settings, d.Entries, s.today())
	return d, nil
}

func (d *dueSet) find(key string) (finance.Due, bool) {
	i := slices.IndexFunc(d.Dues, func(x finance.Due) bool { return x.Key == key })
	if i < 0 {
		return finance.Due{}, false
	}
	return d.Dues[i], true
}

// --- what I have to pay ---------------------------------------------------------------

type payablesData struct {
	KPIs     []kpi
	Open     []finance.Due
	Done     []finance.Due // latest first
	Problem  string
	NoRules  bool // URSSAF and CFE deadlines are not configured
	SinceTip string
}

func (s *Server) payables(w http.ResponseWriter, r *http.Request) {
	_, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := view{Title: "À payer", Nav: "payables", Snapshot: snap}
	set, err := s.loadDues(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	today := s.today()
	d := payablesData{Problem: set.Problem, NoRules: set.Problem == "" && (set.Settings == nil || set.Settings.Dues == nil),
		SinceTip: fmt.Sprintf("%d-%02d-01", today.Year(), (int(today.Month())-1)/3*3+1)}
	var late, soon finance.Cents
	nLate, nSoon := 0, 0
	var next *finance.Due
	for _, x := range set.Dues {
		if x.Kind == finance.Receipt {
			continue
		}
		if !x.Open() {
			d.Done = append(d.Done, x)
			continue
		}
		d.Open = append(d.Open, x)
		switch {
		case x.Late():
			late += x.Remaining
			nLate++
		case x.Days <= 30:
			soon += x.Remaining
			nSoon++
		}
		if next == nil && x.Origin == finance.OriginURSSAF {
			next = &x
		}
	}
	slices.Reverse(d.Done)
	d.Done = d.Done[:min(len(d.Done), 20)]
	var paid finance.Cents
	for _, e := range set.Entries {
		if e.Kind != finance.Receipt && e.Date.Year() == today.Year() {
			paid += e.Amount
		}
	}
	tone := ""
	if nLate > 0 {
		tone = "bad"
	}
	d.KPIs = []kpi{
		{Label: "En retard", Value: late.String(), Sub: num(nLate) + " échéance" + plural(nLate), Tone: tone, Icon: "alert"},
		{Label: "Dans les 30 jours", Value: soon.String(), Sub: num(nSoon) + " échéance" + plural(nSoon), Icon: "clock"},
		{Label: "Payé cette année", Value: paid.String(), Sub: "achats, cotisations et impôts", Icon: "check"},
	}
	if next != nil {
		d.KPIs = append(d.KPIs, kpi{Label: "Prochaine URSSAF", Value: next.Remaining.String(), Sub: "avant le " + next.Date.Format("02/01/2006") + ", estimation", Icon: "shield"})
	}
	v.Data = d
	s.render(w, r, http.StatusOK, "payables", v)
}

// --- what customers owe ---------------------------------------------------------------

type debtorsData struct {
	KPIs    []kpi
	Rows    []finance.Debtor
	Sources []finance.Receivables
	CanRead bool // the live sources can be read from here
}

func (s *Server) debtorList(ctx context.Context) ([]finance.Debtor, []finance.Receivables, error) {
	set, err := s.loadDues(ctx)
	if err != nil {
		return nil, nil, err
	}
	bs, _ := s.billStore()
	recv, err := bs.Receivables(ctx)
	if err != nil {
		return nil, nil, err
	}
	return finance.BuildDebtors(recv, set.Dues, set.Entries, s.today()), recv, nil
}

func (s *Server) debtors(w http.ResponseWriter, r *http.Request) {
	_, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := debtorsData{CanRead: s.Operator != nil}
	if d.Rows, d.Sources, err = s.debtorList(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	var late, total finance.Cents
	n, oldest := 0, 0
	for _, p := range d.Rows {
		late += p.Late
		total += p.Total
		if p.Late > 0 {
			n++
		}
		oldest = max(oldest, p.DaysLate)
	}
	tone := ""
	if n > 0 {
		tone = "bad"
	}
	d.KPIs = []kpi{
		{Label: "En retard", Value: late.String(), Sub: num(n) + " client" + plural(n), Tone: tone, Icon: "alert"},
		{Label: "Total attendu", Value: total.String(), Sub: "factures pas encore payées", Icon: "receipt"},
		{Label: "Plus vieux retard", Value: num(oldest) + " j", Sub: "depuis la date limite", Icon: "clock"},
	}
	s.render(w, r, http.StatusOK, "debtors", view{Title: "Impayés clients", Nav: "debtors", Snapshot: snap, Data: d})
}

// --- who paid with what ---------------------------------------------------------------

type settlementsData struct {
	Year    int
	Years   []option
	Flow    string // "", in, out
	Flows   []option
	Methods []finance.MethodTotal
	In, Out finance.Cents
	Rows    []finance.Entry
	Pager   pager
}

func (s *Server) settlements(w http.ResponseWriter, r *http.Request) {
	_, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ls, ok := s.ledgerStore()
	if !ok {
		s.fail(w, r, errNoBillStore)
		return
	}
	all, err := ls.Entries(r.Context(), finance.EntryFilter{})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := settlementsData{Year: s.today().Year(), Flow: r.URL.Query().Get("sens")}
	years := map[int]bool{d.Year: true}
	for _, e := range all {
		years[e.Date.Year()] = true
	}
	if y, err := strconv.Atoi(r.URL.Query().Get("year")); err == nil && years[y] {
		d.Year = y
	}
	for y := range years {
		d.Years = append(d.Years, option{Value: strconv.Itoa(y), Label: strconv.Itoa(y), Selected: y == d.Year})
	}
	slices.SortFunc(d.Years, func(a, b option) int { return strings.Compare(b.Value, a.Value) })
	d.Flows = options(d.Flow, "", "Encaissé et payé", "in", "Encaissé", "out", "Payé")
	var kept []finance.Entry
	for _, e := range all {
		in := e.Kind == finance.Receipt
		if e.Date.Year() == d.Year && (d.Flow != "in" || in) && (d.Flow != "out" || !in) {
			kept = append(kept, e)
		}
	}
	d.Methods = finance.ByMethod(kept)
	for _, m := range d.Methods {
		d.In += m.In
		d.Out += m.Out
	}
	finance.SortBook(kept)
	slices.Reverse(kept)
	p, lo, hi := paginate(r, len(kept), 50)
	d.Rows, d.Pager = kept[lo:hi], p
	s.render(w, r, http.StatusOK, "settlements", view{Title: "Règlements", Nav: "settlements", Snapshot: snap, Data: d})
}

// --- a new bill -----------------------------------------------------------------------

type billInput struct {
	Kind, Party, Label, Amount, Due, Repeat, Method, Account, Reference, Category, Planned string
}

type billFormData struct {
	In       billInput
	Error    string
	Methods  [][2]string
	Accounts []string
	Planned  []string
}

// accounts lists the cards and accounts already used, for suggestions.
func (s *Server) accounts(ctx context.Context) []string {
	var out []string
	add := func(v string) {
		if v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	if set, err := s.loadDues(ctx); err == nil {
		for _, e := range set.Entries {
			add(e.Account)
		}
		for _, d := range set.Dues {
			add(d.Account)
		}
	}
	slices.Sort(out)
	return out
}

func plannedCharges(st *finance.Settings) []string {
	if st == nil {
		return nil
	}
	var out []string
	for _, n := range st.Nodes {
		out = append(out, n.Name)
	}
	for _, c := range st.Recurring {
		out = append(out, c.Name)
	}
	return out
}

func (s *Server) showBillForm(w http.ResponseWriter, r *http.Request, code int, in billInput, problem string) {
	d := billFormData{In: in, Error: problem, Methods: formMethods, Accounts: s.accounts(r.Context())}
	if st, err := s.settings(); err == nil {
		d.Planned = plannedCharges(st)
	}
	_, snap, _ := s.loadInventory(r.Context())
	v := view{Title: "Nouvelle échéance à payer", Nav: "payables", Snapshot: snap, Crumbs: []crumb{{"À payer", "/facturation/a-payer"}}, Data: d}
	if in.Kind == string(finance.Receipt) {
		v.Title, v.Nav, v.Crumbs = "Nouveau paiement attendu", "debtors", []crumb{{"Impayés clients", "/facturation/impayes"}}
	}
	s.render(w, r, code, "bill", v)
}

func (s *Server) billForm(w http.ResponseWriter, r *http.Request) {
	in := billInput{Kind: string(finance.Purchase)}
	if r.URL.Query().Get("kind") == string(finance.Receipt) {
		in.Kind = string(finance.Receipt)
	}
	s.showBillForm(w, r, http.StatusOK, in, "")
}

func (in billInput) bill(st *finance.Settings, today finance.Date) (finance.Bill, error) {
	b := finance.Bill{Kind: finance.Kind(in.Kind), Party: strings.TrimSpace(in.Party), Label: strings.TrimSpace(in.Label), Repeat: in.Repeat,
		Method: in.Method, Account: strings.TrimSpace(in.Account), Reference: strings.TrimSpace(in.Reference), Category: strings.TrimSpace(in.Category), Planned: in.Planned}
	if b.Party == "" {
		return b, errors.New("Indique à qui ou par qui le paiement est dû.")
	}
	amt, err := finance.ParseEUR(in.Amount)
	if err != nil || amt <= 0 {
		return b, errors.New("Montant invalide, ex. 12,50.")
	}
	due, err := time.Parse("2006-01-02", in.Due)
	if err != nil {
		return b, errors.New("Date limite invalide.")
	}
	if due.Before(today.AddDate(-5, 0, 0)) || due.After(today.AddDate(5, 0, 0)) {
		return b, errors.New("La date limite doit être à moins de cinq ans d'aujourd'hui.")
	}
	b.Amount, b.Due = amt, finance.Date{Time: due}
	for _, v := range []string{b.Party, b.Label, b.Method, b.Account, b.Reference, b.Category} {
		if utf8.RuneCountInString(v) > 200 {
			return b, errors.New("Un champ dépasse 200 caractères.")
		}
	}
	if b.Planned != "" {
		if b.Kind != finance.Purchase || !slices.Contains(plannedCharges(st), b.Planned) {
			return b, errors.New("Cette charge n'est pas dans la configuration des finances.")
		}
		if slices.ContainsFunc(st.Nodes, func(n finance.NodeCost) bool { return n.Name == b.Planned }) {
			b.Node = b.Planned
		}
	}
	if err := b.Validate(); err != nil {
		return b, errors.New("Échéance invalide.")
	}
	return b, nil
}

func (s *Server) billAdd(w http.ResponseWriter, r *http.Request) {
	in := billInput{Kind: r.PostFormValue("kind"), Party: r.PostFormValue("party"), Label: r.PostFormValue("label"), Amount: r.PostFormValue("amount"),
		Due: r.PostFormValue("due"), Repeat: r.PostFormValue("repeat"), Method: r.PostFormValue("method"), Account: r.PostFormValue("account"),
		Reference: r.PostFormValue("reference"), Category: r.PostFormValue("category"), Planned: r.PostFormValue("planned")}
	st, err := s.settings()
	if err != nil {
		st = nil
	}
	b, err := in.bill(st, s.today())
	bs, ok := s.billStore()
	if err == nil && !ok {
		err = errNoBillStore
	}
	if err != nil {
		s.showBillForm(w, r, http.StatusUnprocessableEntity, in, err.Error())
		return
	}
	who := viewerOf(r).Name()
	// Hex only: the id is part of addresses and of the deadlines' keys.
	b.ID = fmt.Sprintf("%x", randomToken()[:8])
	b.CreatedAt, b.CreatedBy = s.Now().UTC().Truncate(time.Millisecond), who
	ctx, cancel := s.detached(r)
	defer cancel()
	if err := s.audited(ctx, who, "bill.add", "bill:"+b.ID, fmt.Sprintf("%s %s %s", b.Party, b.Amount.Decimal(), b.Due.Format("2006-01-02")),
		func() error { return bs.InsertBill(ctx, b) }); err != nil {
		s.showBillForm(w, r, http.StatusInternalServerError, in, err.Error())
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Échéance ajoutée."})
	http.Redirect(w, r, listOf(b.Kind), http.StatusSeeOther)
}

func listOf(k finance.Kind) string {
	if k == finance.Receipt {
		return "/facturation/impayes"
	}
	return "/facturation/a-payer"
}

// --- one deadline ---------------------------------------------------------------------

type dueFormData struct {
	Due      finance.Due
	In       payInput
	Error    string
	Methods  [][2]string
	Accounts []string
	Today    string
	History  []finance.Entry
}

type payInput struct {
	Date      string `json:"date"`                // AAAA-MM-JJ, jour du paiement
	Amount    string `json:"amount"`              // euros, "12.50" ou "12,50"
	Method    string `json:"method"`              // card, transfer, paypal, sepa, cash, cheque...
	Account   string `json:"account,omitempty"`   // carte ou compte utilisé
	Reference string `json:"reference,omitempty"` // pièce justificative
	Note      string `json:"note,omitempty"`
	Settles   bool   `json:"settles"` // plus rien à payer, même si le montant diffère
	Bank      string `json:"-"`       // opération bancaire d'où vient le paiement
	Seen      int    `json:"seen"`    // champ entries de l'échéance lue : un envoi répété est refusé
}

func (s *Server) showDue(w http.ResponseWriter, r *http.Request, code int, set *dueSet, due finance.Due, in *payInput, problem string) {
	d := dueFormData{Due: due, Error: problem, Methods: formMethods, Accounts: s.accounts(r.Context()), Today: s.today().Format("2006-01-02")}
	if in != nil {
		d.In = *in
	} else {
		d.In = payInput{Date: d.Today, Method: due.Method, Account: due.Account, Reference: due.Reference, Settles: true}
		if due.Remaining > 0 {
			d.In.Amount = strings.Replace(due.Remaining.Decimal(), ".", ",", 1)
		}
	}
	d.In.Seen = due.Entries
	for _, e := range set.Entries {
		if e.Bill == due.Key {
			d.History = append(d.History, e)
		}
	}
	_, snap, _ := s.loadInventory(r.Context())
	v := view{Title: "Échéance à payer", Nav: "payables", Snapshot: snap, Crumbs: []crumb{{"À payer", "/facturation/a-payer"}}, Data: d}
	if due.Kind == finance.Receipt {
		v.Title, v.Nav, v.Crumbs = "Paiement attendu", "debtors", []crumb{{"Impayés clients", "/facturation/impayes"}}
	}
	s.render(w, r, code, "due", v)
}

// due reads the deadline of the address, or answers the request itself.
func (s *Server) due(w http.ResponseWriter, r *http.Request) (*dueSet, finance.Due, bool) {
	set, err := s.loadDues(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return nil, finance.Due{}, false
	}
	d, ok := set.find(r.PathValue("key"))
	if !ok {
		s.notFound(w, r)
	}
	return set, d, ok
}

func (s *Server) dueForm(w http.ResponseWriter, r *http.Request) {
	if set, d, ok := s.due(w, r); ok {
		var in *payInput
		if t, err := s.bankTx(r.Context(), r.URL.Query().Get("banque")); err == nil && d.Open() {
			in = &payInput{Date: t.Date.Format("2006-01-02"), Amount: frAmount(max(t.Amount, -t.Amount)), Method: cmp.Or(t.Method, d.Method), Account: t.Account,
				Reference: d.Reference, Settles: true, Bank: t.Key}
		}
		s.showDue(w, r, http.StatusOK, set, d, in, "")
	}
}

// payDue checks and records a payment, for the console and the API.
func (s *Server) payDue(ctx context.Context, actor string, d finance.Due, in payInput) (finance.Entry, error) {
	if !d.Open() {
		return finance.Entry{}, errors.New("Cette échéance est déjà réglée ou classée.")
	}
	if d.Running {
		return finance.Entry{}, errors.New("La période n'est pas terminée : il n'y a encore rien à payer.")
	}
	day, err := time.Parse("2006-01-02", strings.TrimSpace(in.Date))
	if err != nil {
		return finance.Entry{}, errors.New("Date de paiement invalide.")
	}
	if day.After(s.today().Time) {
		return finance.Entry{}, errors.New("La date de paiement ne peut pas être dans le futur.")
	}
	amt, err := finance.ParseEUR(in.Amount)
	if err != nil || amt <= 0 {
		return finance.Entry{}, errors.New("Montant invalide, ex. 12,50.")
	}
	if strings.TrimSpace(in.Method) == "" {
		return finance.Entry{}, errors.New("Choisis le moyen de paiement.")
	}
	for _, v := range []string{in.Method, in.Account, in.Reference} {
		if utf8.RuneCountInString(v) > 200 {
			return finance.Entry{}, errors.New("Un champ dépasse 200 caractères.")
		}
	}
	if utf8.RuneCountInString(in.Note) > 1000 {
		return finance.Entry{}, errors.New("La note dépasse 1000 caractères.")
	}
	if in.Bank != "" {
		if _, err := s.checkBank(ctx, in.Bank); err != nil {
			return finance.Entry{}, err
		}
	}
	l, err := s.ledgerFor(actor)
	if err != nil {
		return finance.Entry{}, err
	}
	e, err := l.PayDue(ctx, d, finance.DuePayment{Date: finance.Date{Time: day}, Amount: amt, Method: strings.TrimSpace(in.Method), Account: strings.TrimSpace(in.Account),
		Reference: in.Reference, Note: strings.TrimSpace(in.Note), Settles: in.Settles, Seen: in.Seen, Bank: in.Bank})
	if errors.Is(err, finance.ErrDuplicate) {
		return e, errors.New("Ce paiement vient déjà d'être enregistré : rien n'a été ajouté.")
	}
	if err != nil {
		s.auditEvent(ctx, actor, "bill.pay", "due:"+d.Key, store.StepFailed, err.Error())
		return e, err
	}
	s.auditEvent(ctx, actor, "bill.pay", "due:"+d.Key, store.StepDone, fmt.Sprintf("n°%d %s %s", e.Seq, e.Amount.Decimal(), e.Method))
	return e, nil
}

func (s *Server) duePay(w http.ResponseWriter, r *http.Request) {
	set, d, ok := s.due(w, r)
	if !ok {
		return
	}
	in := payInput{Date: r.PostFormValue("date"), Amount: r.PostFormValue("amount"), Method: r.PostFormValue("method"), Account: r.PostFormValue("account"),
		Reference: r.PostFormValue("reference"), Note: r.PostFormValue("note"), Settles: r.PostFormValue("settles") != "", Bank: r.PostFormValue("banque")}
	in.Seen, _ = strconv.Atoi(r.PostFormValue("seen"))
	ctx, cancel := s.detached(r)
	defer cancel()
	e, err := s.payDue(ctx, viewerOf(r).Name(), d, in)
	if err != nil {
		s.showDue(w, r, http.StatusUnprocessableEntity, set, d, &in, err.Error())
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: fmt.Sprintf("Paiement noté : %s, écriture n°%d.", e.Amount, e.Seq)})
	if in.Bank != "" {
		http.Redirect(w, r, "/facturation/banque", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, listOf(d.Kind), http.StatusSeeOther)
}

// change runs an audited change on the deadline of the address, then goes
// back to its list.
func (s *Server) change(w http.ResponseWriter, r *http.Request, act, done string, fn func(ctx context.Context, bs finance.BillStore, d finance.Due) error) {
	set, d, ok := s.due(w, r)
	if !ok {
		return
	}
	bs, _ := s.billStore()
	ctx, cancel := s.detached(r)
	defer cancel()
	reason := formText(r, "reason")
	if err := s.audited(ctx, viewerOf(r).Name(), act, "due:"+d.Key, truncate(reason, 200), func() error { return fn(ctx, bs, d) }); err != nil {
		s.showDue(w, r, http.StatusUnprocessableEntity, set, d, nil, err.Error())
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: done})
	http.Redirect(w, r, listOf(d.Kind), http.StatusSeeOther)
}

func (s *Server) dueSkip(w http.ResponseWriter, r *http.Request) {
	reason := formText(r, "reason")
	s.change(w, r, "bill.skip", "Échéance classée sans paiement.", func(ctx context.Context, bs finance.BillStore, d finance.Due) error {
		if reason == "" || utf8.RuneCountInString(reason) > 200 {
			return errors.New("Indique pourquoi, en 200 caractères au plus.")
		}
		if !d.Open() {
			return errors.New("Cette échéance est déjà réglée ou classée.")
		}
		return bs.SaveSkip(ctx, finance.Skip{Key: d.Key, Reason: reason, At: s.Now().UTC().Truncate(time.Millisecond), By: viewerOf(r).Name()})
	})
}

func (s *Server) dueReopen(w http.ResponseWriter, r *http.Request) {
	s.change(w, r, "bill.reopen", "Échéance remise dans la liste.", func(ctx context.Context, bs finance.BillStore, d finance.Due) error {
		return bs.DeleteSkip(ctx, d.Key)
	})
}

// billClose removes an unpaid one-off bill, or stops a repeating one: the
// deadlines already passed stay to be paid.
func (s *Server) billClose(w http.ResponseWriter, r *http.Request) {
	s.change(w, r, "bill.close", "Échéance arrêtée.", func(ctx context.Context, bs finance.BillStore, d finance.Due) error {
		if d.BillID == "" {
			return errors.New("Cette échéance vient de la configuration des finances : change-la dans Réglages, Configuration, Finances.")
		}
		err := bs.CloseBill(ctx, d.BillID, s.today())
		if errors.Is(err, finance.ErrBillNotFound) {
			return errors.New("Cette échéance est déjà arrêtée.")
		}
		return err
	})
}

// dueURL is the page of a deadline.
func dueURL(key string) string { return "/facturation/echeances/" + url.PathEscape(key) }

// daysLabel: "en retard de 3 jours", "aujourd'hui", "dans 12 jours".
func daysLabel(days int) string {
	switch {
	case days < -1:
		return fmt.Sprintf("en retard de %d jours", -days)
	case days == -1:
		return "en retard de 1 jour"
	case days == 0:
		return "aujourd'hui"
	case days == 1:
		return "demain"
	}
	return fmt.Sprintf("dans %d jours", days)
}

func daysTone(days int) string {
	switch {
	case days < 0:
		return "bad"
	case days <= 7:
		return "warn"
	}
	return "muted"
}

func repeatLabel(v string) string {
	return map[string]string{finance.Monthly: "tous les mois", finance.Quarterly: "tous les trimestres", finance.Yearly: "tous les ans"}[v]
}

// --- API ------------------------------------------------------------------------------

func (s *Server) apiDues(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	set, err := s.loadDues(r.Context())
	if err != nil {
		s.Logf("api: dues: %v", err)
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "échéances indisponibles")
		return
	}
	state := r.URL.Query().Get("state")
	kept := []finance.Due{}
	for _, d := range set.Dues {
		if state == "" || state == string(d.State) || state == "late" && d.Late() {
			kept = append(kept, d)
		}
	}
	pageOf(w, r, kept)
}

func (s *Server) apiDebtors(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	rows, _, err := s.debtorList(r.Context())
	if err != nil {
		s.Logf("api: debtors: %v", err)
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "impayés indisponibles")
		return
	}
	pageOf(w, r, rows)
}

func (s *Server) apiDuePay(w http.ResponseWriter, r *http.Request, c *apiCall) {
	var in payInput
	if !decodeJSON(w, r, &in) {
		return
	}
	set, err := s.loadDues(r.Context())
	if err != nil {
		s.Logf("api: dues: %v", err)
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "échéances indisponibles")
		return
	}
	d, ok := set.find(r.PathValue("key"))
	if !ok {
		apiFail(w, r, http.StatusNotFound, "not_found", "échéance inconnue")
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	e, err := s.payDue(ctx, c.actor(), d, in)
	if err != nil {
		apiFail(w, r, http.StatusUnprocessableEntity, "refused", err.Error())
		return
	}
	writeAPI(w, r, http.StatusCreated, e)
}
