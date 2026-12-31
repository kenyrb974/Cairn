package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/store"
)

// The DNS records that lead to the old server of a transfer. Nothing changes
// before a person has chosen each value, and only where a record leads.

// canDNS: the server is of the infrastructure, the record of the network.
func canDNS(v *viewer) bool {
	return v.CanWrite(store.PermInfra) && v.CanWrite(store.PermNetwork)
}

func dnsURL(id string) string { return transfersPath + "/domaines/" + url.PathEscape(id) }

// movableRecords leaves out what was already changed: the inventory may be
// older than that.
func (s *Server) movableRecords(ctx context.Context, inv *core.Inventory, t store.Transfer) []core.RecordMove {
	find := func(ref string) *core.Server {
		if i := slices.IndexFunc(inv.Servers, func(x core.Server) bool { return x.Ref.String() == ref }); i >= 0 {
			return &inv.Servers[i]
		}
		return nil
	}
	from, to := find(t.From), find(t.To)
	if from == nil || to == nil || t.Outside || t.State != store.TransferAccepted {
		return nil
	}
	ports := map[int]int{}
	for _, p := range t.Ports {
		ports[p.From] = p.To
	}
	return slices.DeleteFunc(core.MovableRecords(inv, s.hostLinks(ctx), *from, *to, ports), func(m core.RecordMove) bool {
		return slices.ContainsFunc(t.Records, func(r store.TransferRecord) bool {
			return r.Ref == m.Ref.String() && r.State != store.RecordBack
		})
	})
}

func (s *Server) recordEditor(ref core.SourceRef) (core.RecordEditor, bool) {
	if ref.System == core.SystemExtension {
		if s.Running == nil {
			return nil, false
		}
		return s.Running.Records(ref.Instance)
	}
	if s.Operator == nil {
		return nil, false
	}
	a, _ := s.Operator.Adapter(ref.Instance)
	e, ok := a.(core.RecordEditor)
	return e, ok
}

type recordRow struct {
	core.RecordMove
	Options []option
	Fixed   bool // its DNS cannot be written by Cairn
}

// Field is the name of the choice in the form.
func (r recordRow) Field() string { return "record." + r.Ref.String() }

type dnsData struct {
	transferRow
	Rows    []recordRow
	Back    bool // something can be put back
	Problem string
}

func (s *Server) dnsView(w http.ResponseWriter, r *http.Request, status int, row transferRow, inv *core.Inventory, chosen url.Values, problem string) {
	d := dnsData{transferRow: row, Problem: problem}
	for _, m := range s.movableRecords(r.Context(), inv, row.Transfer) {
		x := recordRow{RecordMove: m}
		_, ok := s.recordEditor(m.Ref)
		x.Fixed = !ok
		pick := ""
		if m.Guess.IsValid() && m.Sure {
			pick = m.Guess.String()
		}
		if chosen != nil {
			pick = chosen.Get(x.Field())
		}
		for _, o := range m.Options {
			label := o.String()
			if m.Type != "SRV" {
				label = o.Addr().String()
			}
			x.Options = append(x.Options, option{Value: o.String(), Label: label, Selected: o.String() == pick})
		}
		d.Rows = append(d.Rows, x)
	}
	d.Back = slices.ContainsFunc(row.Records, func(x store.TransferRecord) bool { return x.State != store.RecordBack })
	_, snap, _ := s.loadInventory(r.Context())
	s.render(w, r, status, "transfer_dns", view{Title: "Domaines du serveur", Nav: "transfers", Snapshot: snap, Back: transferURL(row.ID),
		Crumbs: []crumb{{"Transferts", transfersPath}, {"Transfert", transferURL(row.ID)}}, Data: d})
}

// dnsRequest finds the transfer for someone who may change its records.
func (s *Server) dnsRequest(w http.ResponseWriter, r *http.Request) (row transferRow, inv *core.Inventory, ok bool) {
	if !canDNS(viewerOf(r)) {
		s.forbidden(w, r, store.Write(store.PermNetwork))
		return row, nil, false
	}
	if row, ok = s.findTransfer(w, r); !ok {
		return row, nil, false
	}
	if row.State != store.TransferAccepted {
		s.notFound(w, r)
		return row, nil, false
	}
	inv, _, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return row, nil, false
	}
	return row, inv, true
}

func (s *Server) dnsPage(w http.ResponseWriter, r *http.Request) {
	if row, inv, ok := s.dnsRequest(w, r); ok {
		s.dnsView(w, r, http.StatusOK, row, inv, nil, "")
	}
}

func (s *Server) dnsChange(w http.ResponseWriter, r *http.Request) {
	row, inv, ok := s.dnsRequest(w, r)
	if !ok {
		return
	}
	refuse := func(problem string) {
		s.dnsView(w, r, http.StatusUnprocessableEntity, row, inv, r.PostForm, problem)
	}
	type change struct {
		core.RecordMove
		to netip.AddrPort
	}
	var list []change
	moved := map[string]netip.Addr{} // the names that change with the others
	for _, m := range s.movableRecords(r.Context(), inv, row.Transfer) {
		v := r.PostFormValue(recordRow{RecordMove: m}.Field())
		if v == "" {
			continue
		}
		i := slices.IndexFunc(m.Options, func(o netip.AddrPort) bool { return o.String() == v })
		if i < 0 {
			refuse("Les adresses ont changé depuis l'affichage : choisis à nouveau.")
			return
		}
		list = append(list, change{m, m.Options[i]})
		if m.Type != "SRV" {
			moved[m.Name] = m.Options[i].Addr()
		}
	}
	if len(list) == 0 {
		refuse("Choisis au moins un domaine à changer.")
		return
	}
	var records []store.TransferRecord
	by := viewerOf(r).Name()
	for _, c := range list {
		to, err := c.Target(inv, moved, c.to)
		if err != nil {
			refuse(fmt.Sprintf("Aucun nom connu ne mène à %s : change aussi l'adresse de %s, ou crée ce nom dans ton DNS.", c.to.Addr(), c.From.Target))
			return
		}
		if to != c.From {
			records = append(records, store.TransferRecord{Ref: c.Ref.String(), Zone: c.ZoneRef.ID, Type: c.Type, Name: c.Name, From: c.From.Target, FromPort: c.From.Port, To: to.Target, ToPort: to.Port, By: by})
		}
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	t := row.Transfer
	f := &flash{Tone: "ok", Title: "Domaines changés. Les joueurs peuvent garder l'ancienne adresse en mémoire encore quelques minutes."}
	for _, rec := range records {
		rec.At, rec.State = s.Now().UTC(), store.RecordAsked
		t.Records = append(t.Records, rec)
		last := len(t.Records) - 1
		err := s.setRecord(ctx, &t, last, by, rec.State)
		if err != nil {
			f = &flash{Tone: "error", Title: "Un domaine n'a pas été changé. Les suivants non plus.", Lines: []string{rec.Name, dnsError(err)}}
			break
		}
	}
	s.notify(r, f)
	http.Redirect(w, r, dnsURL(row.ID), http.StatusSeeOther)
}

// setRecord applies t.Records[i], or takes it back when it was applied. What
// is about to be done is written first.
func (s *Server) setRecord(ctx context.Context, t *store.Transfer, i int, by, state string) error {
	x := &t.Records[i]
	from, to := core.DNSValue{Target: x.From, Port: x.FromPort}, core.DNSValue{Target: x.To, Port: x.ToPort}
	done, act := store.RecordDone, "dns.record"
	if state != store.RecordAsked {
		from, to, done, act = to, from, store.RecordBack, "dns.record.back"
	}
	parts := strings.SplitN(x.Ref, ":", 3)
	if len(parts) != 3 {
		return errors.New("référence illisible")
	}
	ref := core.SourceRef{System: parts[0], Instance: parts[1], ID: parts[2]}
	editor, ok := s.recordEditor(ref)
	if !ok {
		return errors.New("ce DNS n'est plus relié à Cairn")
	}
	save := func() error {
		saved, err := s.transferStore().SaveTransfer(ctx, *t)
		if err == nil {
			*t = saved
		}
		return err
	}
	if state == store.RecordAsked {
		if err := save(); err != nil {
			return err
		}
		x = &t.Records[i]
	}
	err := s.audited(ctx, by, act, x.Ref, x.Type+" "+x.Name+" "+from.String()+" -> "+to.String(), func() error {
		return editor.SetRecord(ctx, x.Zone, ref.ID, from, to)
	})
	var refused *httpx.StatusError
	var no *core.Refusal
	switch {
	case err == nil:
		x.State = done
	case state == store.RecordAsked && (errors.Is(err, core.ErrRecordChanged) || errors.As(err, &refused) || errors.As(err, &no)):
		t.Records = slices.Delete(t.Records, i, i+1) // surely not written
	default:
		return err
	}
	return errors.Join(err, save())
}

func dnsError(err error) string {
	var refused *httpx.StatusError
	switch {
	case errors.Is(err, core.ErrRecordChanged):
		return "Cet enregistrement a changé depuis la dernière collecte : relance une collecte, puis recommence."
	case errors.As(err, &refused) && (refused.Code == http.StatusForbidden || refused.Code == http.StatusUnauthorized):
		return "La clé de ce DNS ne peut que lire. Chez Cloudflare, ajoute au jeton le droit DNS en écriture (Edit) ; chez OVHcloud, PUT sur les enregistrements et POST sur refresh."
	}
	return truncateRunes(err.Error(), 300)
}

// dnsBack puts every record back, the last one first.
func (s *Server) dnsBack(w http.ResponseWriter, r *http.Request) {
	row, _, ok := s.dnsRequest(w, r)
	if !ok {
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	t := row.Transfer
	var lines []string
	for i := len(t.Records) - 1; i >= 0; i-- {
		if t.Records[i].State == store.RecordBack {
			continue
		}
		if err := s.setRecord(ctx, &t, i, viewerOf(r).Name(), store.RecordDone); err != nil {
			lines = append(lines, t.Records[i].Name+" : "+dnsError(err))
			if !errors.Is(err, core.ErrRecordChanged) {
				break // the DNS does not answer or refuses: the others would too
			}
		}
	}
	f := &flash{Tone: "ok", Title: "Domaines remis comme avant."}
	if len(lines) > 0 {
		f = &flash{Tone: "error", Title: "Tous les domaines n'ont pas été remis.", Lines: lines}
	}
	s.notify(r, f)
	http.Redirect(w, r, dnsURL(row.ID), http.StatusSeeOther)
}
