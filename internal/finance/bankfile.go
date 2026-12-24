package finance

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// Bank statements downloaded from the bank: OFX (Shine) and CAMT.053
// (Vivid Business), both standard formats.

const maxBankTxs = 20000

var (
	ErrBankFormat = errors.New("unknown statement format")
	ErrBankEmpty  = errors.New("no transaction in the statement")
)

// Statement is what a file held. Skipped rows are not in euros, still
// pending, or unreadable.
type Statement struct {
	Format  string // OFX or CAMT.053
	Txs     []BankTx
	Skipped int
}

// ParseStatement recognises the format from the content. account is the
// name given by the user; it identifies the bank account only when the file
// has no number.
func ParseStatement(raw []byte, account string) (*Statement, error) {
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(raw) { // old OFX files are in Windows-1252
		dec, err := charmap.Windows1252.NewDecoder().Bytes(raw)
		if err != nil {
			return nil, ErrBankFormat
		}
		raw = dec
	}
	var st *Statement
	var err error
	switch head := raw[:min(len(raw), 4096)]; {
	case bytes.Contains(bytes.ToUpper(head), []byte("<OFX>")):
		st, err = parseOFX(raw)
	case bytes.Contains(head, []byte("BkToCstmrStmt")):
		st, err = parseCAMT(raw)
	default:
		return nil, ErrBankFormat
	}
	if err != nil {
		return nil, err
	}
	if len(st.Txs) == 0 {
		return nil, ErrBankEmpty
	}
	if len(st.Txs) > maxBankTxs {
		return nil, fmt.Errorf("more than %d transactions", maxBankTxs)
	}
	// Without a reference from the bank, identical lines of a day are told
	// apart by their rank.
	rank := map[string]int{}
	for i := range st.Txs {
		t := &st.Txs[i]
		t.Party, t.Label = cleanText(t.Party), cleanText(t.Label)
		base := strings.Join([]string{cmp.Or(t.number, "name:"+strings.ToLower(account)), t.ref, t.Date.Format("2006-01-02"), t.Amount.Decimal()}, "\x00")
		if t.ref == "" {
			base += "\x00" + t.Party + "\x00" + t.Label
			rank[base]++
			base += fmt.Sprintf("\x00%d", rank[base])
		}
		sum := sha256.Sum256([]byte(base))
		t.Key, t.Account = hex.EncodeToString(sum[:12]), account
	}
	return st, nil
}

func cleanText(s string) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)), " ")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:199]) + "…"
	}
	return s
}

func (s *Statement) add(t BankTx, amount, day, currency string) {
	c, err := ParseEUR(strings.TrimPrefix(strings.TrimSpace(amount), "+"))
	d, derr := time.Parse("2006-01-02", day)
	if err != nil || derr != nil || c == 0 || currency != "" && currency != "EUR" {
		s.Skipped++
		return
	}
	t.Amount, t.Date = c, Date{d}
	s.Txs = append(s.Txs, t)
}

// --- OFX ------------------------------------------------------------------------------

var ofxTag = regexp.MustCompile(`<(/?)([A-Za-z0-9._]+)>([^<]*)`)

// parseOFX reads both forms of OFX: 1.x, where values have no closing tag,
// and 2.x, which is XML.
func parseOFX(raw []byte) (*Statement, error) {
	st := &Statement{Format: "OFX"}
	var number, currency string
	var tx map[string]string // nil outside a transaction
	for _, m := range ofxTag.FindAllSubmatch(raw, -1) {
		tag, val := strings.ToUpper(string(m[2])), strings.TrimSpace(html.UnescapeString(string(m[3])))
		switch {
		case tag == "STMTTRN" && len(m[1]) == 0:
			tx = map[string]string{}
		case tag == "STMTTRN":
			if tx == nil {
				continue
			}
			day := tx["DTPOSTED"]
			if len(day) >= 8 {
				day = day[:4] + "-" + day[4:6] + "-" + day[6:8]
			}
			t := BankTx{Party: cmp.Or(tx["NAME"], tx["MEMO"]), number: number, ref: tx["FITID"]}
			if tx["MEMO"] != t.Party {
				t.Label = tx["MEMO"]
			}
			t.Method = guessMethod(map[string]string{"POS": "card", "ATM": "card", "XFER": "transfer", "DIRECTDEBIT": "sepa", "CHECK": "cheque"}[strings.ToUpper(tx["TRNTYPE"])], t.Party+" "+t.Label)
			st.add(t, tx["TRNAMT"], day, cmp.Or(tx["CURSYM"], currency))
			tx = nil
		case len(m[1]) != 0:
		case tx != nil:
			if _, seen := tx[tag]; !seen { // ACCTID of the other side stays in tx
				tx[tag] = val
			}
		case tag == "CURDEF":
			currency, number = val, "" // a new statement starts
		case tag == "ACCTID":
			number = val
		}
	}
	return st, nil
}

// --- CAMT.053 -------------------------------------------------------------------------

type camtParty struct {
	Name  string `xml:"Nm"`
	Name2 string `xml:"Pty>Nm"` // since version 08
}

type camtDetails struct {
	Ref   string    `xml:"Refs>AcctSvcrRef"`
	TxID  string    `xml:"Refs>TxId"`
	Dbtr  camtParty `xml:"RltdPties>Dbtr"`
	Cdtr  camtParty `xml:"RltdPties>Cdtr"`
	Texts []string  `xml:"RmtInf>Ustrd"`
}

type camtDoc struct {
	Statements []struct {
		IBAN    string `xml:"Acct>Id>IBAN"`
		Other   string `xml:"Acct>Id>Othr>Id"`
		Entries []struct {
			Amount struct {
				Value    string `xml:",chardata"`
				Currency string `xml:"Ccy,attr"`
			} `xml:"Amt"`
			Side   string `xml:"CdtDbtInd"`
			Status struct {
				Text string `xml:",chardata"`
				Code string `xml:"Cd"` // since version 08
			} `xml:"Sts"`
			Day     string        `xml:"BookgDt>Dt"`
			Time    string        `xml:"BookgDt>DtTm"`
			ValDay  string        `xml:"ValDt>Dt"`
			ValTime string        `xml:"ValDt>DtTm"`
			Ref     string        `xml:"AcctSvcrRef"`
			Family  string        `xml:"BkTxCd>Domn>Fmly>Cd"`
			Info    string        `xml:"AddtlNtryInf"`
			Details []camtDetails `xml:"NtryDtls>TxDtls"`
		} `xml:"Ntry"`
	} `xml:"BkToCstmrStmt>Stmt"`
}

func parseCAMT(raw []byte) (*Statement, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil } // already UTF-8
	var doc camtDoc
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("CAMT.053: %w", err)
	}
	st := &Statement{Format: "CAMT.053"}
	for _, s := range doc.Statements {
		for _, e := range s.Entries {
			side := strings.TrimSpace(e.Side)
			if code := cmp.Or(strings.TrimSpace(e.Status.Code), strings.TrimSpace(e.Status.Text)); code != "" && code != "BOOK" || side != "CRDT" && side != "DBIT" {
				st.Skipped++
				continue
			}
			t := BankTx{number: cmp.Or(strings.TrimSpace(s.IBAN), strings.TrimSpace(s.Other)), ref: strings.TrimSpace(e.Ref)}
			var texts []string
			if len(e.Details) == 1 { // a grouped entry has no single payer
				d := e.Details[0]
				t.ref = cmp.Or(t.ref, strings.TrimSpace(d.Ref), strings.TrimSpace(d.TxID))
				other := d.Cdtr
				if side == "CRDT" {
					other = d.Dbtr
				}
				t.Party = cmp.Or(strings.TrimSpace(other.Name), strings.TrimSpace(other.Name2))
				texts = d.Texts
			}
			t.Label = strings.TrimSpace(strings.Join(texts, " "))
			if info := strings.TrimSpace(e.Info); t.Label == "" {
				t.Label = info
			}
			if t.Party == "" {
				t.Party, t.Label = t.Label, ""
			}
			t.Method = guessMethod(map[string]string{"CCRD": "card", "MCRD": "card", "ICDT": "transfer", "RCDT": "transfer", "IRCT": "transfer", "RRCT": "transfer", "RDDT": "sepa", "IDDT": "sepa"}[strings.TrimSpace(e.Family)], t.Party+" "+t.Label+" "+e.Info)
			amt := strings.TrimSpace(e.Amount.Value)
			if strings.HasPrefix(amt, "-") {
				st.Skipped++ // the standard forbids it: the side gives the sign
				continue
			}
			if side == "DBIT" {
				amt = "-" + amt
			}
			day := strings.TrimSpace(cmp.Or(e.Day, e.Time, e.ValDay, e.ValTime))
			st.add(t, amt, day[:min(len(day), 10)], e.Amount.Currency)
		}
	}
	return st, nil
}

// guessMethod completes the code of the bank with the words French banks
// use. The user can change it when recording.
func guessMethod(code, text string) string {
	if code != "" {
		return code
	}
	words := strings.FieldsFunc(strings.ToUpper(text), func(r rune) bool { return !unicode.IsLetter(r) })
	for _, w := range words {
		switch w {
		case "CB", "CARTE", "CARD":
			return "card"
		case "PRLV", "PRELEVEMENT", "PRÉLÈVEMENT":
			return "sepa"
		case "VIR", "VIREMENT", "TRANSFER":
			return "transfer"
		case "PAYPAL":
			return "paypal"
		}
	}
	return ""
}
