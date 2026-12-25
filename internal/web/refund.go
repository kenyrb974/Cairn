package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
)

// Money given back on a receipt. Cairn writes it in the ledger; the refund
// itself is made in the bank or the payment service.

func (s *Server) refundRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /facturation/livre/{seq}/rembourser", s.writer(store.PermFinance, s.refundForm))
	mux.HandleFunc("POST /facturation/livre/{seq}/rembourser", s.writer(store.PermFinance, s.refundEntry))
}

// refundInput is a refund, from the form or the API.
type refundInput struct {
	Amount    string `json:"amount"`              // euros, "1.50" or "1,50", positive
	Date      string `json:"date"`                // AAAA-MM-JJ, day the money went back
	Reason    string `json:"reason"`              // motif, écrit dans le livre
	Method    string `json:"method,omitempty"`    // empty: like the payment
	Reference string `json:"reference,omitempty"` // empty: made from the invoice
	Account   string `json:"account,omitempty"`   // carte ou compte utilisé
	Known     int    `json:"known"`               // remboursements déjà inscrits sur cette recette : évite les doublons
	Bank      string `json:"-"`                   // bank line it comes from
}

// ledgerProblem says in French what the ledger refused.
func ledgerProblem(err error) error {
	for known, text := range map[error]string{
		finance.ErrNotFound:       "Cette écriture n'existe pas.",
		finance.ErrNotRefundable:  "Seule une recette ni annulée ni déjà remboursée en entier peut être remboursée.",
		finance.ErrRefundTooBig:   "Le remboursement dépasse ce qu'il reste de cette recette.",
		finance.ErrRefundTooEarly: "Le remboursement ne peut pas être daté d'avant le paiement.",
		finance.ErrRefundStale:    "Un remboursement de cette recette vient déjà d'être inscrit : vérifie le livre avant de recommencer.",
		finance.ErrHasRefunds:     "Cette recette a un remboursement : annule d'abord le remboursement.",
	} {
		if errors.Is(err, known) {
			return errors.New(text)
		}
	}
	return err
}

func (s *Server) refundLedgerEntry(ctx context.Context, actor string, seq int64, in refundInput) (finance.Entry, error) {
	amount, err := finance.ParseEUR(strings.TrimSpace(in.Amount))
	if err != nil || amount <= 0 {
		return finance.Entry{}, errors.New("Montant invalide : écris par exemple 1,50, sans signe moins.")
	}
	d, err := time.Parse("2006-01-02", strings.TrimSpace(in.Date))
	if err != nil {
		return finance.Entry{}, errDate
	}
	if d.After(s.today().Time) {
		return finance.Entry{}, errors.New("Le remboursement ne peut pas être dans le futur.")
	}
	r := finance.Refund{Amount: amount, Date: finance.Date{Time: d}, Note: strings.TrimSpace(in.Reason), Method: strings.TrimSpace(in.Method),
		Reference: strings.TrimSpace(in.Reference), Account: strings.TrimSpace(in.Account), Known: in.Known, Bank: in.Bank}
	if r.Note == "" || utf8.RuneCountInString(r.Note) > 500 {
		return finance.Entry{}, errors.New("Motif obligatoire, en 500 caractères au plus.")
	}
	for _, v := range []string{r.Method, r.Reference, r.Account} {
		if utf8.RuneCountInString(v) > 200 {
			return finance.Entry{}, errors.New("Un champ dépasse 200 caractères.")
		}
	}
	l, err := s.ledgerFor(actor)
	if err != nil {
		return finance.Entry{}, err
	}
	if r.Bank != "" {
		if _, err := s.checkBank(ctx, r.Bank); err != nil {
			return finance.Entry{}, err
		}
	}
	target := "ledger:" + strconv.FormatInt(seq, 10)
	e, err := l.Refund(ctx, seq, r)
	if err != nil {
		s.auditEvent(ctx, actor, "finance.refund", target, store.StepFailed, err.Error())
		return e, ledgerProblem(err)
	}
	s.auditEvent(ctx, actor, "finance.refund", target, store.StepDone, fmt.Sprintf("écriture n°%d, %s", e.Seq, e.Amount.Decimal()))
	return e, nil
}

type refundData struct {
	Entry    finance.Entry
	In       refundInput
	Error    string
	Given    finance.Refunds
	Left     finance.Cents
	Can      bool
	Today    string
	Methods  [][2]string
	Accounts []string
}

// showRefund shows the form. in is nil when it opens.
func (s *Server) showRefund(w http.ResponseWriter, r *http.Request, code int, in *refundInput, problem string) {
	e, ok := s.findEntry(r)
	if !ok || e.Kind != finance.Receipt {
		s.notFound(w, r)
		return
	}
	ls, _ := s.ledgerStore()
	all, err := ls.Entries(r.Context(), finance.EntryFilter{})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := refundData{Entry: e, Error: problem, Given: finance.RefundsBySeq(all)[e.Seq], Today: dateText(s.today()), Methods: formMethods, Accounts: s.accounts(r.Context())}
	d.Left = e.Amount - d.Given.Amount
	d.Can = e.Refundable(d.Given)
	for _, x := range all {
		d.Can = d.Can && x.Cancels != e.Seq
	}
	if in == nil {
		in = &refundInput{Date: d.Today, Known: d.Given.Count}
		if t, err := s.bankTx(r.Context(), r.URL.Query().Get("banque")); err == nil && t.Amount < 0 {
			in.Amount, in.Date, in.Method, in.Account, in.Bank = frAmount(-t.Amount), dateText(t.Date), t.Method, t.Account, t.Key
		}
	}
	d.In = *in
	_, snap, _ := s.loadInventory(r.Context())
	s.render(w, r, code, "refund", view{Title: fmt.Sprintf("Rembourser l'écriture n°%d", e.Seq), Nav: "ledger", Snapshot: snap,
		Crumbs: []crumb{{"Recettes et achats", "/facturation/livre"}}, Data: d})
}

func (s *Server) refundForm(w http.ResponseWriter, r *http.Request) {
	s.showRefund(w, r, http.StatusOK, nil, "")
}

func (s *Server) refundEntry(w http.ResponseWriter, r *http.Request) {
	orig, ok := s.findEntry(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	in := refundInput{Amount: r.PostFormValue("amount"), Date: r.PostFormValue("date"), Reason: r.PostFormValue("reason"), Method: r.PostFormValue("method"),
		Reference: r.PostFormValue("reference"), Account: r.PostFormValue("account"), Bank: r.PostFormValue("banque")}
	in.Known, _ = strconv.Atoi(r.PostFormValue("known"))
	ctx, cancel := s.detached(r)
	defer cancel()
	e, err := s.refundLedgerEntry(ctx, viewerOf(r).Name(), orig.Seq, in)
	if err != nil {
		s.showRefund(w, r, http.StatusUnprocessableEntity, &in, err.Error())
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: fmt.Sprintf("Remboursement inscrit : écriture n°%d, %s.", e.Seq, e.Amount)})
	back := "/facturation/livre"
	if e.Bank != "" {
		back = "/facturation/banque"
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

func (s *Server) apiEntryRefund(w http.ResponseWriter, r *http.Request, c *apiCall) {
	seq, err := strconv.ParseInt(r.PathValue("seq"), 10, 64)
	if err != nil || seq <= 0 {
		apiFail(w, r, http.StatusBadRequest, "bad_request", "numéro d'écriture invalide")
		return
	}
	var in refundInput
	if !decodeJSON(w, r, &in) {
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	e, err := s.refundLedgerEntry(ctx, c.actor(), seq, in)
	if err != nil {
		apiFail(w, r, http.StatusUnprocessableEntity, "refused", err.Error())
		return
	}
	writeAPI(w, r, http.StatusCreated, e)
}
