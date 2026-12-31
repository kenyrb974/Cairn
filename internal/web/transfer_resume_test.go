package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

// A copy that wrote nothing yet and starts again much later saves the target
// anew: its owner may have used it since.
func TestTargetIsSavedAgain(t *testing.T) {
	s, _, p, _, to, _ := moveServer(t)
	ctx := t.Context()
	was := s.Now()
	x := store.Transfer{ID: "T1234567", To: to.Ref.String(), State: store.TransferCopying, Before: "old", BeforeAt: &was, CreatedAt: was}
	if err := s.transferStore().AddTransfer(ctx, x); err != nil {
		t.Fatal(err)
	}
	p.snaps["old"] = map[string]string{}
	m := &moving{s: s, t: x, dst: &movePlace{p, to.Ref.ID}}
	if err := m.refreshBefore(ctx); err != nil || m.t.Before != "old" {
		t.Errorf("fresh: %v, %q", err, m.t.Before)
	}
	s.Now = func() time.Time { return was.Add(time.Hour) }
	if err := m.refreshBefore(ctx); err != nil || m.t.Before != "" || len(p.snaps) != 0 {
		t.Errorf("an hour later: %v, %q, %d kept", err, m.t.Before, len(p.snaps))
	}
}

// stuck makes snapshots that never end, and refuses to delete at first.
type stuck struct {
	*movePlace
	deny bool
}

func (x *stuck) Snapshot(ctx context.Context, name string) (string, error) {
	id, _ := x.movePlace.Snapshot(ctx, name)
	return id, core.ErrAccepted
}

func (x *stuck) DeleteSnapshot(ctx context.Context, id string) error {
	if x.deny {
		return errors.New("no answer")
	}
	return x.movePlace.DeleteSnapshot(ctx, id)
}

// A snapshot nobody could follow or delete is not forgotten.
func TestStraySnapshots(t *testing.T) {
	s, _, p, _, to, _ := moveServer(t)
	ctx := t.Context()
	x := store.Transfer{ID: "T1234567", To: to.Ref.String(), State: store.TransferCopying, CreatedAt: s.Now(), Check: "check"}
	if err := s.transferStore().AddTransfer(ctx, x); err != nil {
		t.Fatal(err)
	}
	p.snaps["check"] = map[string]string{}
	place := &stuck{&movePlace{p, to.Ref.ID}, true}
	m := &moving{s: s, t: x, dst: place}
	if err := m.snapshot(ctx, m.dst, &m.t.Before, "x"); !errors.Is(err, core.ErrAccepted) || m.t.Before != "" {
		t.Errorf("not followed: %v, %q", err, m.t.Before)
	}
	m.dropCheck(ctx)
	if saved, _ := s.transferStore().Transfer(ctx, x.ID); len(saved.Strays) != 2 || !saved.Strays[0].Target || saved.Check != "" {
		t.Errorf("saved: %+v", saved)
	}
	if m.forget(ctx); len(m.t.Strays) != 2 {
		t.Errorf("forgotten though still there: %+v", m.t.Strays)
	}
	place.deny = false
	if m.forget(ctx); len(m.t.Strays) != 0 || len(p.snaps) != 0 {
		t.Errorf("left: %+v, %d", m.t.Strays, len(p.snaps))
	}
}

// Cairn stopped between the decision to go back and its operation.
func TestReturnWithoutOperation(t *testing.T) {
	s, st, _, from, to, wait := moveServer(t)
	h := handler(t, s)
	ops := loginAs(t, st, h, "ops")
	if err := st.AddTransfer(t.Context(), store.Transfer{ID: "T1234567", From: from.Ref.String(), To: to.Ref.String(), CreatedAt: s.Now(), State: store.TransferReturning}); err != nil {
		t.Fatal(err)
	}
	page := transferURL("T1234567")
	if _, body := ops.get(page); !strings.Contains(body, "/revenir") {
		t.Error("no way out")
	}
	ops.post(page, page+"/revenir", url.Values{"confirm": {to.Ref.ID}})
	wait(page)
	if x, _ := st.Transfer(t.Context(), "T1234567"); x.State != store.TransferReturned {
		t.Errorf("%+v", x)
	}
}

// A record someone changed since stays as it is, and does not keep the others
// from being put back.
func TestDomainsBackDespiteOne(t *testing.T) {
	s, st, _, from, to, _ := moveServer(t)
	d := &fakeDNS{now: map[string]core.DNSValue{"r1": {Target: "10.0.0.1"}, "r2": {Target: "changed"}}}
	s.Operator = dnsOperator{s.Operator, d}
	h := handler(t, s)
	rec := func(id string) store.TransferRecord {
		return store.TransferRecord{Ref: "cloudflare:cf:" + id, Zone: "z1", Type: "A", Name: id + ".example.net", From: "203.0.113.10", To: "10.0.0.1", State: store.RecordDone}
	}
	if err := st.AddTransfer(t.Context(), store.Transfer{ID: "T1", From: from.Ref.String(), To: to.Ref.String(), CreatedAt: s.Now(), State: store.TransferAccepted,
		Records: []store.TransferRecord{rec("r1"), rec("r2")}}); err != nil {
		t.Fatal(err)
	}
	ops := loginAs(t, st, h, "ops")
	if res, _ := ops.post(dnsURL("T1"), transferURL("T1")+"/domaines/remettre", url.Values{}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("%d", res.StatusCode)
	}
	x, _ := st.Transfer(t.Context(), "T1")
	if x.Records[0].State != store.RecordBack || x.Records[1].State != store.RecordDone || d.now["r1"].Target != "203.0.113.10" || d.now["r2"].Target != "changed" {
		t.Errorf("%+v, %v", x.Records, d.now)
	}
	if _, body := ops.get(dnsURL("T1")); !strings.Contains(body, "r2.example.net : ") {
		t.Error("the one left is not named")
	}
}
