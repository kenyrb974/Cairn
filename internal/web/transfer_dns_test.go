package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/store"
)

type fakeDNS struct {
	now  map[string]core.DNSValue
	deny bool
}

func (d *fakeDNS) SetRecord(_ context.Context, zone, record string, from, to core.DNSValue) error {
	switch {
	case d.deny:
		return &httpx.StatusError{Code: http.StatusForbidden}
	case zone != "z1" || d.now[record] != from:
		return core.ErrRecordChanged
	}
	d.now[record] = to
	return nil
}

type dnsOperator struct {
	Operator
	d *fakeDNS
}

func (o dnsOperator) Adapter(name string) (any, bool) {
	if name == "cf" {
		return o.d, true
	}
	return o.Operator.Adapter(name)
}

func TestTransferDomains(t *testing.T) {
	s, st, _, from, to, _ := moveServer(t)
	d := &fakeDNS{now: map[string]core.DNSValue{"r1": {Target: "203.0.113.10"}}, deny: true}
	s.Operator = dnsOperator{s.Operator, d}
	h := handler(t, s)
	addUser(t, st, "infra", store.RoleInfra)
	ops, infra := loginAs(t, st, h, "ops"), loginAs(t, st, h, "infra")
	x := store.Transfer{ID: "T1", From: from.Ref.String(), To: to.Ref.String(), CreatedAt: s.Now(), State: store.TransferReady}
	if err := st.AddTransfer(t.Context(), x); err != nil {
		t.Fatal(err)
	}
	page := dnsURL("T1")
	if res, _ := ops.get(page); res.StatusCode != http.StatusNotFound {
		t.Errorf("before the copy is kept: %d", res.StatusCode)
	}
	x, _ = st.Transfer(t.Context(), "T1")
	x.State = store.TransferAccepted
	if _, err := st.SaveTransfer(t.Context(), x); err != nil {
		t.Fatal(err)
	}
	if res, _ := infra.get(page); res.StatusCode != http.StatusForbidden {
		t.Errorf("without the right on the network: %d", res.StatusCode)
	}
	if _, body := ops.get(transferURL("T1")); !strings.Contains(body, page) {
		t.Error("the transfer does not lead to its domains")
	}
	const field = "record.cloudflare:cf:r1"
	if _, body := ops.get(page); !strings.Contains(body, `name="`+field+`"`) || !strings.Contains(body, "play.example.net") || strings.Contains(body, "www.example.net") {
		t.Error("the form")
	}
	send := func(v string) (*http.Response, string) {
		return ops.post(page, transferURL("T1")+"/domaines", url.Values{field: {v}})
	}
	for _, v := range []string{"", "198.51.100.66:0"} {
		if res, _ := send(v); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%q: %d", v, res.StatusCode)
		}
	}
	state := func() store.Transfer { x, _ := st.Transfer(t.Context(), "T1"); return x }

	send("10.0.0.1:0")
	if _, body := ops.get(page); !strings.Contains(body, "ne peut que lire") || len(state().Records) != 0 {
		t.Errorf("a token that only reads: %+v", state().Records)
	}
	d.deny = false
	send("10.0.0.1:0")
	if r := state().Records; len(r) != 1 || r[0].State != store.RecordDone || r[0].By != "ops" || d.now["r1"].Target != "10.0.0.1" {
		t.Fatalf("%+v, %v", r, d.now)
	}
	if _, body := ops.get(page); strings.Contains(body, `name="`+field+`"`) {
		t.Error("offered twice")
	}
	ops.post(page, transferURL("T1")+"/domaines/remettre", url.Values{})
	if r := state().Records; r[0].State != store.RecordBack || d.now["r1"].Target != "203.0.113.10" {
		t.Errorf("%+v, %v", r, d.now)
	}
	if log := auditText(t, st); !strings.Contains(log, "A play.example.net 203.0.113.10") {
		t.Error("the audit log")
	}
}
