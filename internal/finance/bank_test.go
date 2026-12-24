package finance

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func readStatement(t *testing.T, file, account string) *Statement {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "bank", file))
	if err != nil {
		t.Fatal(err)
	}
	st, err := ParseStatement(raw, account)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

type wantTx struct {
	day    string
	amount Cents
	party  string
	label  string
	method string
}

func checkTxs(t *testing.T, st *Statement, skipped int, want []wantTx) {
	t.Helper()
	if len(st.Txs) != len(want) || st.Skipped != skipped {
		t.Fatalf("%d lines, %d skipped: %+v", len(st.Txs), st.Skipped, st.Txs)
	}
	keys := map[string]bool{}
	for i, w := range want {
		x := st.Txs[i]
		if got := (wantTx{x.Date.Format("2006-01-02"), x.Amount, x.Party, x.Label, x.Method}); got != w {
			t.Errorf("line %d = %+v, want %+v", i, got, w)
		}
		keys[x.Key] = true
	}
	if len(keys) != len(want) {
		t.Error("two lines share a key")
	}
}

func TestParseOFX(t *testing.T) {
	st := readStatement(t, "shine.ofx", "Shine")
	checkTxs(t, st, 1, []wantTx{
		{"2026-12-12", -8500, "URSSAF", "CB URSSAF T3", "card"},
		{"2026-12-10", -2340, "Café & Cie", "Déjeuner client", ""}, // Windows-1252, comma, entity
		{"2026-12-09", 2400, "BOB LEROY", "VIR FAC-9104", "transfer"},
		{"2026-12-08", -50000, "Vers Vivid", "", "transfer"},
		{"2026-12-08", -50000, "Vers Vivid", "", "transfer"}, // no reference: a real second transfer
	})
	// The keys come from the account number, not from the name typed.
	if again := readStatement(t, "shine.ofx", "autre nom"); again.Txs[0].Key != st.Txs[0].Key || again.Txs[4].Key != st.Txs[4].Key {
		t.Error("the key changed with the name")
	}
	xml := `<?xml version="1.0"?><?OFX OFXHEADER="200"?><OFX><CURDEF>EUR</CURDEF><STMTTRN><TRNTYPE>POS</TRNTYPE><DTPOSTED>20261201</DTPOSTED><TRNAMT>-5</TRNAMT><FITID>1</FITID><NAME>X</NAME></STMTTRN></OFX>`
	v2, err := ParseStatement([]byte(xml), "a")
	if err != nil || len(v2.Txs) != 1 || v2.Txs[0].Amount != -500 || v2.Txs[0].Method != "card" {
		t.Errorf("OFX 2: %+v, %v", v2, err)
	}
}

func TestParseCAMT(t *testing.T) {
	checkTxs(t, readStatement(t, "vivid.camt053.xml", "Vivid"), 2, []wantTx{
		{"2026-12-11", -6499, "OVH SAS", "Serveur eu1", "card"},
		{"2026-12-10", 12000, "Association Les Joueurs", "", "transfer"},
		{"2026-12-09", 7550, "Versement groupé", "", ""},
	})
}

func TestParseStatementRefuses(t *testing.T) {
	for in, want := range map[string]error{
		"Date;Montant\n01/12/2026;12": ErrBankFormat, "": ErrBankFormat, "%PDF-1.7": ErrBankFormat, "<OFX></OFX>": ErrBankEmpty,
	} {
		if _, err := ParseStatement([]byte(in), "a"); !errors.Is(err, want) {
			t.Errorf("%q: %v", in, err)
		}
	}
	if _, err := ParseStatement([]byte("<Document><BkToCstmrStmt><Stmt>"), "a"); err == nil {
		t.Error("truncated XML accepted")
	}
}

func FuzzParseStatement(f *testing.F) {
	for _, n := range []string{"shine.ofx", "vivid.camt053.xml"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "bank", n))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(raw)
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		if st, err := ParseStatement(raw, "a"); err == nil && len(st.Txs) == 0 {
			t.Error("no transaction and no error")
		}
	})
}

func TestMatchBank(t *testing.T) {
	tx := func(key, day string, amount Cents, party string) BankTx {
		return BankTx{Key: key, Account: "Shine", Date: on(day), Amount: amount, Party: party}
	}
	txs := []BankTx{
		tx("near", "2026-03-10", -1000, "A"), tx("same", "2026-03-12", -1000, "A"), // one entry on the 12th
		tx("tied", "2026-03-01", -2000, "B"), tx("cancelled", "2026-03-01", -3000, "C"), tx("far", "2026-03-01", -4000, "D"),
		tx("refund", "2026-03-01", -500, "E"), tx("other", "2026-03-01", -700, "F"),
		tx("urssaf", "2026-02-02", -30000, "PRLV URSSAF"), tx("bill", "2026-03-04", -6499, "OVH"),
		tx("carol", "2026-03-20", 1200, "VIR CAROL DUPONT"), tx("grouped", "2026-03-20", 1200, "STRIPE"),
		tx("invoice", "2026-03-03", 800, "ALICE MARTIN"), tx("twins", "2026-03-03", 900, "?"),
	}
	e := func(seq int64, k Kind, day string, amount Cents) Entry {
		return Entry{Seq: seq, Kind: k, Date: on(day), Amount: amount}
	}
	cancelled, counter := e(3, Purchase, "2026-03-01", 3000), e(4, Purchase, "2026-03-01", -3000)
	counter.Cancels = 3
	tied, vivid := e(2, Levy, "2026-01-01", 1), e(7, Purchase, "2026-03-01", 700)
	tied.Bank, vivid.Account = "tied", "Vivid"
	alice, carol := e(8, Receipt, "2026-03-20", 1200), e(9, Receipt, "2026-03-18", 1200)
	alice.Party, alice.Method = "Alice Martin <a@example.com>", "card"
	carol.Party, carol.Method = "Carol Dupont", "transfer"
	entries := []Entry{e(1, Purchase, "2026-03-12", 1000), tied, cancelled, counter, e(5, Purchase, "2026-03-07", 4000), e(6, Receipt, "2026-03-01", -500), vivid, alice, carol}
	dues := []Due{
		{Key: "u", Kind: Levy, Origin: OriginURSSAF, State: DueOpen, Date: on("2026-01-31"), Remaining: 29000, Estimated: true},
		{Key: "b", Kind: Purchase, State: DueOpen, Date: on("2026-03-05"), Remaining: 6499},
	}
	inv := func(id, party string, amount Cents) OpenInvoice {
		return OpenInvoice{Source: "x:y", ExternalID: id, Party: party, Amount: amount}
	}
	recv := []Receivables{{Invoices: []OpenInvoice{inv("1", "Alice Martin <a@example.com>", 800), inv("2", "Bob", 800), inv("3", "Chloé", 900), inv("4", "David", 900)}}}
	got := map[string]BankLine{}
	for _, l := range MatchBank(txs, entries, dues, recv) {
		got[l.Key] = l
	}
	for key, seq := range map[string]int64{"near": 0, "same": 1, "tied": 2, "cancelled": 0, "far": 0, "refund": 6, "other": 0, "carol": 9, "grouped": 0} {
		var have int64
		if x := got[key].Entry; x != nil {
			have = x.Seq
		}
		if have != seq {
			t.Errorf("%s: entry %d, want %d", key, have, seq)
		}
	}
	if d := got["urssaf"].Due; d == nil || d.Key != "u" {
		t.Errorf("urssaf: %+v", d)
	}
	if d := got["bill"].Due; d == nil || d.Key != "b" {
		t.Errorf("bill: %+v", d)
	}
	if i := got["invoice"].Invoice; i == nil || i.ExternalID != "1" {
		t.Errorf("invoice: %+v", i)
	}
	if i := got["twins"].Invoice; i != nil {
		t.Errorf("two possible invoices, one proposed: %+v", i)
	}
}
