package extension

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/action"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

func TestBillingIsChecked(t *testing.T) {
	all := []string{PermProvide, PermBilling, PermLink}
	list := func(f func(*protocol.CollectedService)) *protocol.Collected {
		s := protocol.CollectedService{ID: "1", CustomerID: "c1", Name: "game", Status: "active"}
		f(&s)
		return &protocol.Collected{Servers: []protocol.CollectedServer{{ID: "101", Name: "own"}},
			Customers: []protocol.CollectedCustomer{{ID: "c1", Email: "alice@example.net"}}, Services: []protocol.CollectedService{s}}
	}
	p, err := collected("com.example.x", all, list(func(s *protocol.CollectedService) { s.ServerID = "101" }), time.Now())
	if err != nil || len(p.Customers) != 1 || len(p.Services) != 1 {
		t.Fatalf("%+v, %v", p, err)
	}
	if s := p.Services[0]; s.Ref.Instance != "com.example.x/billing" || s.CustomerID != "c1" || s.CustomerEmail != "alice@example.net" || s.ServerRef != "extension:com.example.x:101" || !s.CreatedAt.IsZero() {
		t.Errorf("%+v", s)
	}
	for name, c := range map[string]*protocol.Collected{
		"status":              list(func(s *protocol.CollectedService) { s.Status = "paid" }),
		"no name":             list(func(s *protocol.CollectedService) { s.Name = " " }),
		"unknown customer":    list(func(s *protocol.CollectedService) { s.CustomerID = "c2" }),
		"unknown server":      list(func(s *protocol.CollectedService) { s.ServerID = "102" }),
		"two servers":         list(func(s *protocol.CollectedService) { s.ServerID, s.Server = "101", "pterodactyl:eu:5" }),
		"of an extension":     list(func(s *protocol.CollectedService) { s.Server = "extension:com.other.y:5" }),
		"not a reference":     list(func(s *protocol.CollectedService) { s.Server = "5" }),
		"address":             list(func(s *protocol.CollectedService) { s.IPs = []string{"x"} }),
		"e-mail":              {Customers: []protocol.CollectedCustomer{{ID: "c1", Email: "Bob <bob@example.net>"}}},
		"nobody":              {Customers: []protocol.CollectedCustomer{{ID: "c1"}}},
		"twice the same":      {Customers: []protocol.CollectedCustomer{{ID: "c1", Name: "a"}, {ID: "c1", Name: "b"}}},
		"too many (customer)": {Customers: make([]protocol.CollectedCustomer, maxBilled+1)},
	} {
		if _, err := collected("com.example.x", all, c, time.Now()); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := collected("com.example.x", []string{PermProvide}, list(func(*protocol.CollectedService) {}), time.Now()); err == nil {
		t.Error("without inventory:provide-billing: accepted")
	}
	if _, err := collected("com.example.x", []string{PermProvide, PermBilling}, list(func(s *protocol.CollectedService) { s.Server = "pterodactyl:eu:5" }), time.Now()); err == nil || !strings.Contains(err.Error(), PermLink) {
		t.Errorf("without inventory:link: %v", err)
	}
}

var shopPerms = []string{PermProvide, PermBilling, PermLink, PermSuspend, PermDomains, PermRecords}

// eu is a panel that follows nothing by itself.
type eu struct{ off map[string]bool }

func (p eu) Suspend(_ context.Context, id string) error   { p.off[id] = true; return nil }
func (p eu) Unsuspend(_ context.Context, id string) error { p.off[id] = false; return nil }
func (p eu) Server(_ context.Context, id string) (core.Server, error) {
	return core.Server{Ref: core.SourceRef{System: "pterodactyl", Instance: "eu", ID: id}, Suspended: p.off[id]}, nil
}

func TestBillingSuspends(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("shop", perms(shopPerms...))
	inv, ctx := b.brings(), t.Context()
	for _, id := range []string{"5", "6"} {
		inv.Servers = append(inv.Servers, core.Server{Ref: core.SourceRef{System: "pterodactyl", Instance: "eu", ID: id}, Name: id})
	}
	inv.Links = core.LinkServices(inv.Services, inv.Servers, nil)
	if len(inv.Links) != 3 || inv.Links[0].Method != core.LinkExtension {
		t.Fatalf("links: %+v", inv.Links)
	}
	panel := eu{off: map[string]bool{}}
	run := func(op action.Op, id string) error {
		plan, err := action.NewPlan(inv, op, "extension:"+probeID+"/billing:"+id, func(name string) (any, bool) {
			if x, ok := strings.CutPrefix(name, action.ExtensionName("")); ok {
				return b.sup.Billing(x)
			}
			return panel, name == "eu"
		})
		if err != nil {
			return err
		}
		r := &action.Runner{Store: b.st, Actor: "keny", Out: io.Discard, Now: time.Now, Confirm: func(string, string) bool { return true }}
		return r.Run(ctx, plan)
	}
	if err := run(action.Suspend, "1"); err != nil || !panel.off["5"] {
		t.Errorf("suspend: %v %v", err, panel.off)
	}
	if now := b.brings(); now.Services[0].Status != core.StatusSuspended {
		t.Error("the list still says active")
	}
	var no *core.Refusal
	if err := run(action.Suspend, "3"); !errors.As(err, &no) || no.Reason != "paid by hand" || panel.off["6"] {
		t.Errorf("refused: %v %v", err, panel.off)
	}
	if err := run(action.Suspend, "2"); !errors.Is(err, action.ErrNotCapable) {
		t.Errorf("a server Cairn cannot suspend: %v", err)
	}
	if err := b.a.Disable(ctx, "keny", probeID); err != nil {
		t.Fatal(err)
	}
	b.waitState(probeID, StateDisabled)
	if err := run(action.Suspend, "1"); !errors.Is(err, action.ErrNotCapable) {
		t.Errorf("once stopped: %v", err)
	}
}

func TestRecordsMove(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("shop", perms(shopPerms...))
	b.brings()
	ctx := t.Context()
	dns, ok := b.sup.Records(probeID + "/domains")
	if !ok {
		t.Fatal("not allowed")
	}
	old, next := core.DNSValue{Target: "203.0.113.9"}, core.DNSValue{Target: "203.0.113.77"}
	if err := dns.SetRecord(ctx, "example.net", "r1", old, next); err != nil {
		t.Error(err)
	}
	if err := dns.SetRecord(ctx, "example.net", "r1", old, next); !errors.Is(err, core.ErrRecordChanged) {
		t.Errorf("already elsewhere: %v", err)
	}
	if err := dns.SetRecord(ctx, "other.net", "r1", next, old); !errors.Is(err, core.ErrRecordChanged) {
		t.Errorf("another zone: %v", err)
	}
	var no *core.Refusal
	if err := dns.SetRecord(ctx, "example.net", "r2", old, next); !errors.As(err, &no) {
		t.Errorf("refused: %v", err)
	}
	if err := dns.SetRecord(ctx, "example.net", "r3", old, next); !errors.Is(err, core.ErrUnconfirmed) {
		t.Errorf("said yes, did nothing: %v", err)
	}
}

func TestShopNeedsPermissions(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("shop", perms(PermProvide, PermBilling, PermLink, PermDomains))
	if _, ok := b.sup.Records(probeID + "/domains"); ok {
		t.Error("changes records without domains:write")
	}
	if _, ok := b.sup.Billing(probeID + "/billing"); ok {
		t.Error("suspends without services:suspend")
	}
}

// An editor must accept every permission Cairn knows.
func TestSchemaKnowsPermissions(t *testing.T) {
	raw, err := os.ReadFile("../../docs/extension-manifest.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Properties struct {
			Permissions struct {
				Items struct {
					Pattern string `json:"pattern"`
				} `json:"items"`
			} `json:"permissions"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(s.Properties.Permissions.Items.Pattern)
	for _, p := range permInfos {
		if !re.MatchString(p.ID) {
			t.Errorf("%s: refused by the schema", p.ID)
		}
	}
}
