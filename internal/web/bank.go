package web

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
)

// Bank statements: a file downloaded from the bank is read, compared with
// the ledger, then forgotten. Cairn has no access to the bank.

const maxStatementBytes = 5 << 20

func (s *Server) bankRoutes(mux *http.ServeMux) {
	const bill = store.RoleBilling
	mux.HandleFunc("GET /facturation/banque", s.space(bill, s.bank))
	mux.HandleFunc("POST /facturation/banque", s.writerUpTo(maxStatementBytes+maxFormBytes, bill, s.bankImport))
	mux.HandleFunc("POST /facturation/banque/{key}/ignorer", s.writer(bill, s.bankIgnore))
	mux.HandleFunc("POST /facturation/banque/{key}/reprendre", s.writer(bill, s.bankRestore))
	mux.HandleFunc("POST /facturation/banque/releves/{id}/retirer", s.writer(bill, s.bankForget))
}

func (s *Server) bankStore() (finance.BankStore, bool) {
	st, ok := s.Store.(finance.BankStore)
	return st, ok
}

type bankData struct {
	KPIs     []kpi
	Error    string
	Account  string // kept after an error
	Accounts []string
	State    string
	States   []option
	From     string
	Froms    []option
	Rows     []finance.BankLine
	Pager    pager
	Imports  []finance.BankImport
	Empty    bool // nothing imported yet
}

func (s *Server) bank(w http.ResponseWriter, r *http.Request) {
	s.showBank(w, r, http.StatusOK, "", "")
}

func (s *Server) showBank(w http.ResponseWriter, r *http.Request, code int, account, problem string) {
	_, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	bk, ok := s.bankStore()
	if !ok {
		s.fail(w, r, errNoBillStore)
		return
	}
	txs, err := bk.BankTxs(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	set, err := s.loadDues(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	bs, _ := s.billStore()
	recv, err := bs.Receivables(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := bankData{Error: problem, Account: account, Accounts: s.accounts(r.Context()), Imports: finance.BankImports(txs), Empty: len(txs) == 0,
		State: cmp.Or(r.URL.Query().Get("etat"), "todo"), From: r.URL.Query().Get("account")}
	for _, name := range []string{"Shine", "Vivid"} {
		if !slices.Contains(d.Accounts, name) {
			d.Accounts = append(d.Accounts, name)
		}
	}
	d.States = options(d.State, "todo", "À traiter", "matched", "Dans le livre", "ignored", "Ignorées", "all", "Toutes")
	var in, out finance.Cents
	todo, matched, ignored := 0, 0, 0
	names := []string{}
	for _, l := range finance.MatchBank(txs, set.Entries, set.Dues, recv) {
		if !slices.Contains(names, l.Account) {
			names = append(names, l.Account)
		}
		if d.From != "" && d.From != l.Account {
			continue
		}
		state := "todo"
		switch {
		case l.Entry != nil:
			state = "matched"
			matched++
		case l.Ignored != "":
			state = "ignored"
			ignored++
		default:
			todo++
			if l.Amount > 0 {
				in += l.Amount
			} else {
				out -= l.Amount
			}
		}
		if d.State == state || d.State == "all" {
			d.Rows = append(d.Rows, l)
		}
	}
	slices.Sort(names)
	d.Froms = []option{{Label: "Tous les comptes", Selected: d.From == ""}}
	for _, n := range names {
		d.Froms = append(d.Froms, option{Value: n, Label: n, Selected: n == d.From})
	}
	p, lo, hi := paginate(r, len(d.Rows), 50)
	d.Rows, d.Pager = d.Rows[lo:hi], p
	tone := ""
	if todo > 0 {
		tone = "warn"
	}
	d.KPIs = []kpi{
		{Label: "À traiter", Value: num(todo), Sub: "opérations sans écriture", Tone: tone, Icon: "clock"},
		{Label: "Reçu à expliquer", Value: in.String(), Sub: "entrées sans recette", Icon: "receipt"},
		{Label: "Payé à expliquer", Value: out.String(), Sub: "sorties sans achat", Icon: "alert"},
		{Label: "Dans le livre", Value: num(matched), Sub: num(ignored) + " ignorée" + plural(ignored), Icon: "check"},
	}
	s.render(w, r, code, "bank", view{Title: "Banque", Nav: "bank", Snapshot: snap, Data: d})
}

func (s *Server) bankImport(w http.ResponseWriter, r *http.Request) {
	account := strings.TrimSpace(r.PostFormValue("account"))
	refuse := func(msg string) { s.showBank(w, r, http.StatusUnprocessableEntity, account, msg) }
	if account == "" || utf8.RuneCountInString(account) > 60 {
		refuse("Donne un nom au compte, en 60 caractères au plus.")
		return
	}
	bk, ok := s.bankStore()
	if !ok {
		refuse(errNoBillStore.Error())
		return
	}
	f, _, err := r.FormFile("file")
	if err != nil {
		refuse("Choisis le fichier du relevé.")
		return
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxStatementBytes+1))
	if err != nil || len(raw) > maxStatementBytes {
		refuse("Ce fichier est trop gros : 5 Mo au plus. Exporte une période plus courte.")
		return
	}
	st, err := finance.ParseStatement(raw, account)
	switch {
	case errors.Is(err, finance.ErrBankFormat):
		refuse("Format non reconnu. Exporte le relevé en OFX (Shine) ou en CAMT.053 (Vivid Business).")
		return
	case errors.Is(err, finance.ErrBankEmpty):
		refuse("Aucune opération en euros lisible dans ce fichier.")
		return
	case err != nil:
		refuse("Ce fichier est abîmé ou incomplet : exporte-le à nouveau.")
		return
	}
	who, id := viewerOf(r).Name(), fmt.Sprintf("%x", randomToken()[:8])
	for i := range st.Txs {
		t := &st.Txs[i]
		t.Import, t.Format, t.ImportedAt, t.ImportedBy = id, st.Format, s.Now().UTC().Truncate(time.Millisecond), who
	}
	ctx, cancel := detached(r)
	defer cancel()
	added := 0
	if err := s.audited(ctx, who, "bank.import", "bank:"+id, fmt.Sprintf("%s %s, %d lignes", account, st.Format, len(st.Txs)), func() error {
		added, err = bk.SaveBankTxs(ctx, st.Txs)
		return err
	}); err != nil {
		s.showBank(w, r, http.StatusInternalServerError, account, err.Error())
		return
	}
	fl := &flash{Tone: "ok", Title: fmt.Sprintf("Relevé lu : %d nouvelles opérations, %d déjà connues.", added, len(st.Txs)-added)}
	if st.Skipped > 0 {
		fl.Tone = "warn"
		fl.Lines = []string{fmt.Sprintf("%d lignes laissées de côté : en attente, illisibles ou pas en euros.", st.Skipped)}
	}
	s.notify(r, fl)
	http.Redirect(w, r, "/facturation/banque", http.StatusSeeOther)
}

// bankBack returns to the list with the filters the form came from.
func bankBack(r *http.Request) string {
	q := url.Values{}
	for _, k := range []string{"etat", "account", "page"} {
		if v := r.PostFormValue(k); v != "" {
			q.Set(k, v)
		}
	}
	if len(q) == 0 {
		return "/facturation/banque"
	}
	return "/facturation/banque?" + q.Encode()
}

func (s *Server) bankSet(w http.ResponseWriter, r *http.Request, act, reason, done string) {
	bk, ok := s.bankStore()
	if !ok {
		s.fail(w, r, errNoBillStore)
		return
	}
	key := r.PathValue("key")
	if _, err := s.bankTx(r.Context(), key); err != nil {
		s.notFound(w, r)
		return
	}
	ctx, cancel := detached(r)
	defer cancel()
	if err := s.audited(ctx, viewerOf(r).Name(), act, "bank:"+key, reason, func() error { return bk.IgnoreBankTx(ctx, key, reason) }); err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: done})
	http.Redirect(w, r, bankBack(r), http.StatusSeeOther)
}

func (s *Server) bankIgnore(w http.ResponseWriter, r *http.Request) {
	s.bankSet(w, r, "bank.ignore", cmp.Or(truncate(formText(r, "reason"), 200), "virement interne ou sans écriture"), "Opération ignorée.")
}

func (s *Server) bankRestore(w http.ResponseWriter, r *http.Request) {
	s.bankSet(w, r, "bank.restore", "", "Opération remise à traiter.")
}

// bankForget removes the lines of one file, e.g. imported under the wrong
// name. The ledger is not touched.
func (s *Server) bankForget(w http.ResponseWriter, r *http.Request) {
	bk, ok := s.bankStore()
	if !ok {
		s.fail(w, r, errNoBillStore)
		return
	}
	ctx, cancel := detached(r)
	defer cancel()
	n := 0
	id := r.PathValue("id")
	if err := s.audited(ctx, viewerOf(r).Name(), "bank.forget", "bank:"+id, "", func() (err error) {
		n, err = bk.DeleteBankImport(ctx, id)
		return err
	}); err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: fmt.Sprintf("Relevé retiré : %d opérations. Le livre n'a pas changé.", n)})
	http.Redirect(w, r, "/facturation/banque", http.StatusSeeOther)
}

// --- from a bank line to the ledger ---------------------------------------------------

func (s *Server) bankTx(ctx context.Context, key string) (finance.BankTx, error) {
	bk, ok := s.bankStore()
	if !ok {
		return finance.BankTx{}, errNoBillStore
	}
	txs, err := bk.BankTxs(ctx)
	if err != nil {
		return finance.BankTx{}, err
	}
	i := slices.IndexFunc(txs, func(t finance.BankTx) bool { return t.Key == key })
	if i < 0 {
		return finance.BankTx{}, finance.ErrBankTxNotFound
	}
	return txs[i], nil
}

// checkBank refuses a line that is unknown or already has its entry. It
// returns how many entries it had, cancelled ones included.
func (s *Server) checkBank(ctx context.Context, key string) (int, error) {
	if _, err := s.bankTx(ctx, key); errors.Is(err, finance.ErrBankTxNotFound) {
		return 0, errors.New("Cette opération bancaire n'existe plus.")
	} else if err != nil {
		return 0, err
	}
	ls, ok := s.ledgerStore()
	if !ok {
		return 0, errNoBillStore
	}
	all, err := ls.Entries(ctx, finance.EntryFilter{})
	if err != nil {
		return 0, err
	}
	if slices.ContainsFunc(finance.LiveEntries(all), func(e finance.Entry) bool { return e.Bank == key }) {
		return 0, errors.New("Cette opération bancaire est déjà dans le livre.")
	}
	n := 0
	for _, e := range all {
		if e.Bank == key {
			n++
		}
	}
	return n, nil
}

func frAmount(c finance.Cents) string { return strings.Replace(c.Decimal(), ".", ",", 1) }

// entryFromBank prefills a receipt or a purchase.
func entryFromBank(t finance.BankTx) entryInput {
	in := entryInput{Kind: string(t.EntryKind()), Date: t.Date.Format("2006-01-02"), Amount: frAmount(t.Amount), Party: t.Party,
		Method: t.Method, Reference: t.Label, Account: t.Account, Bank: t.Key}
	if t.Amount < 0 {
		in.Amount = frAmount(-t.Amount)
	}
	return in
}
