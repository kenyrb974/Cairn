package finance

import (
	"encoding/csv"
	"io"
	"sort"
	"strconv"
	"strings"
)

// frDecimal writes 1234,56 (French spreadsheets).
func frDecimal(c Cents) string { return strings.Replace(c.Decimal(), ".", ",", 1) }

// SortBook puts entries in book order: payment day, then number.
func SortBook(entries []Entry) {
	sort.SliceStable(entries, func(i, j int) bool {
		if !entries[i].Date.Equal(entries[j].Date.Time) {
			return entries[i].Date.Before(entries[j].Date.Time)
		}
		return entries[i].Seq < entries[j].Seq
	})
}

// WriteLedgerCSV writes entries as semicolon CSV with French decimals.
func WriteLedgerCSV(w io.Writer, entries []Entry) error {
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	cw.Write([]string{"numero", "date", "client_fournisseur", "mode_reglement", "piece", "montant", "source", "id_source", "noeud", "categorie", "annule", "note", "empreinte", "compte", "rembourse"})
	for _, e := range entries {
		cancels := ""
		if e.Cancels != 0 {
			cancels = strconv.FormatInt(e.Cancels, 10)
		}
		refunds := ""
		if e.Refunds != 0 {
			refunds = strconv.FormatInt(e.Refunds, 10)
		}
		cw.Write([]string{
			strconv.FormatInt(e.Seq, 10), e.Date.Format("2006-01-02"), csvSafe(e.Party), csvSafe(e.Method), csvSafe(e.Reference),
			frDecimal(e.Amount), csvSafe(e.Source), csvSafe(e.ExternalID), csvSafe(e.Node), csvSafe(e.Category), cancels, csvSafe(e.Note), e.Hash, csvSafe(e.Account), refunds,
		})
	}
	cw.Flush()
	return cw.Error()
}

// WriteReportCSV writes one line per month.
func WriteReportCSV(w io.Writer, rep Report) error {
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	cw.Write([]string{"mois", "ca", "taux", "urssaf", "cfe", "noeuds", "recurrent", "achats", "frais_variables", "resultat", "cumul", "seuil", "ecart"})
	for _, r := range rep.Rows {
		cw.Write([]string{r.Month.Format("2006-01"), frDecimal(r.Turnover), strings.Replace(strconv.FormatFloat(r.Rate, 'f', 1, 64), ".", ",", 1),
			frDecimal(r.Contributions), frDecimal(r.CFE), frDecimal(r.NodeCosts), frDecimal(r.Recurring), frDecimal(r.Purchases), frDecimal(r.Variable), frDecimal(r.Result), frDecimal(r.Cumulative), frDecimal(r.BreakEven), frDecimal(r.BreakEvenGap)})
	}
	cw.Flush()
	return cw.Error()
}

// WriteDebtorsCSV writes one line per invoice still to pay.
func WriteDebtorsCSV(w io.Writer, debtors []Debtor) error {
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	cw.Write([]string{"client", "facture", "date_limite", "jours_de_retard", "reste_a_payer", "source"})
	for _, p := range debtors {
		for _, d := range p.Debts {
			due := ""
			if !d.Due.IsZero() {
				due = d.Due.Format("2006-01-02")
			}
			cw.Write([]string{csvSafe(d.Party), csvSafe(d.Reference), due, strconv.Itoa(d.DaysLate), frDecimal(d.Amount), csvSafe(d.Source)})
		}
	}
	cw.Flush()
	return cw.Error()
}

// csvSafe stops a spreadsheet from running a client name such as
// "=HYPERLINK(...)" as a formula (names come from the billing system).
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// YearlyTurnover sums receipts per calendar year (all sources).
func YearlyTurnover(entries []Entry) map[int]Cents { return yearlyTurnover(entries) }
