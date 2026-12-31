package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

type fakeSource struct {
	name string
	kind Kind
	p    *Partial
	err  error
}

func (f *fakeSource) Name() string                              { return f.name }
func (f *fakeSource) System() string                            { return "fake" }
func (f *fakeSource) Kind() Kind                                { return f.kind }
func (f *fakeSource) Collect(context.Context) (*Partial, error) { return f.p, f.err }

func keptRef(source, id string) SourceRef { return SourceRef{System: "fake", Instance: source, ID: id} }

// reading collects as Cairn does, through JSON as in the database.
func reading(t *testing.T, prev *Inventory, at time.Time, list ...Collector) *Inventory {
	t.Helper()
	inv := Collect(t.Context(), list, nil, func() time.Time { return at })
	Keep(inv, prev, nil)
	raw, err := json.Marshal(WithManual(inv, Manual{}))
	if err != nil {
		t.Fatal(err)
	}
	var out Inventory
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return &out
}

func fleet(n int) *Partial {
	p := &Partial{Nodes: []Node{{Ref: keptRef("panel", "1"), Name: "n1"}}}
	for i := range n {
		id := fmt.Sprint(i + 1)
		p.Servers = append(p.Servers, Server{Ref: keptRef("panel", id), Name: "s" + id, ExternalID: id, NodeID: "1", UUID: "u" + id})
	}
	return p
}

func TestASilentPanelIsShownAsItWas(t *testing.T) {
	start := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	panel := &fakeSource{name: "panel", kind: KindPanel, p: fleet(2)}
	bill := &fakeSource{name: "bill", kind: KindBilling, p: &Partial{Services: []Service{{Ref: keptRef("bill", "1"), Name: "one", Status: StatusActive, PanelType: "fake"}}}}
	vault := &fakeSource{name: "vault", kind: KindBackup, p: &Partial{Backups: []Backup{{Ref: keptRef("vault", "b"), Hint: BackupHint{Kind: HintServerUUID, ID: "u1"}}}}}
	first := reading(t, nil, start, panel, bill, vault)
	if len(first.Links) != 1 || first.Kept != nil || first.Known() != first {
		t.Fatalf("links %v, kept %v", first.Links, first.Kept)
	}

	panel.p, panel.err = nil, errors.New("down")
	second := reading(t, first, start.Add(15*time.Minute), panel, bill, vault)
	third := reading(t, second, start.Add(30*time.Minute), panel, bill, vault)
	for _, inv := range []*Inventory{second, third} {
		if len(inv.Servers)+len(inv.Nodes)+len(inv.Links) != 0 || inv.Backups[0].Target != nil {
			t.Error("the reading itself holds more than what was read")
		}
		if s := inv.Sources[0]; s.OK || !s.KeptAt.Equal(start) {
			t.Errorf("source %+v", s)
		}
		k := WithManual(inv, Manual{}).Known()
		if len(k.Servers) != 2 || len(k.Nodes) != 1 || !slices.Equal(k.Links, first.Links) || len(k.Errors) != 1 || k.Sources[0].OK {
			t.Errorf("shown: %d servers, %d nodes, links %v, errors %v", len(k.Servers), len(k.Nodes), k.Links, k.Errors)
		}
		if b := k.Backups[0]; b.Target == nil || b.Target.ID != "1" {
			t.Errorf("backup of %v", b.Target)
		}
		if inv.Backups[0].Target != nil {
			t.Error("the reading was changed by showing it")
		}
	}

	if late := reading(t, third, start.Add(keepFor+time.Hour), panel, bill, vault); late.Kept != nil || !late.Sources[0].KeptAt.IsZero() {
		t.Error("kept for ever")
	}
	panel.p, panel.err = fleet(1), nil
	if back := reading(t, third, start.Add(time.Hour), panel, bill, vault); back.Kept != nil || len(back.Known().Servers) != 1 {
		t.Error("the old word stays after the source answered")
	}
}

// A billing system that falls silent after the panel did.
func TestTwoSourcesFallSilentOneAfterTheOther(t *testing.T) {
	start := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	panel := &fakeSource{name: "panel", kind: KindPanel, p: fleet(2)}
	bill := &fakeSource{name: "bill", kind: KindBilling, p: &Partial{Customers: []Customer{{Ref: keptRef("bill", "9")}}}}
	inv := reading(t, nil, start, panel, bill)
	panel.err = errors.New("down")
	inv = reading(t, inv, start.Add(time.Hour), panel, bill)
	bill.err = errors.New("down")
	inv = reading(t, inv, start.Add(2*time.Hour), panel, bill)
	if k := inv.Known(); len(k.Servers) != 2 || len(k.Customers) != 1 {
		t.Errorf("%d servers, %d customers", len(k.Servers), len(k.Customers))
	}
	if !inv.Sources[0].KeptAt.Equal(start) || !inv.Sources[1].KeptAt.Equal(start.Add(time.Hour)) {
		t.Errorf("sources %+v", inv.Sources)
	}
}

func TestASourceThatSuddenlyListsNothingIsNotBelievedAtOnce(t *testing.T) {
	start := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	panel := &fakeSource{name: "panel", kind: KindPanel, p: fleet(6)}
	first := reading(t, nil, start, panel)
	panel.p = &Partial{}
	doubt := reading(t, first, start.Add(time.Hour), panel)
	if doubt.Sources[0].OK || len(doubt.Errors) != 1 || len(doubt.Known().Servers) != 6 {
		t.Errorf("source %+v, errors %v", doubt.Sources[0], doubt.Errors)
	}
	doubt = reading(t, doubt, start.Add(2*time.Hour), panel)
	if doubt.Sources[0].OK || len(doubt.Known().Servers) != 6 {
		t.Error("believed at the second reading")
	}
	if sure := reading(t, doubt, start.Add(doubtFor+time.Hour), panel); !sure.Sources[0].OK || sure.Kept != nil {
		t.Errorf("still not believed after a day: %+v", sure.Sources[0])
	}

	panel.p = fleet(2) // a small park may well be emptied
	first = reading(t, nil, start, panel)
	panel.p = &Partial{}
	if inv := reading(t, first, start.Add(time.Hour), panel); !inv.Sources[0].OK {
		t.Error("an emptied small panel is in error")
	}
}

// While the billing system is not believed, the server it settled must not go
// to the service of an extension.
func TestADoubtedBillingSystemKeepsItsServers(t *testing.T) {
	start := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	full := &Partial{}
	for i := range 6 {
		id := fmt.Sprint(i + 1)
		full.Services = append(full.Services, Service{Ref: keptRef("bill", id), Name: "s" + id, Status: StatusActive, PanelType: "fake"})
	}
	bill := &fakeSource{name: "bill", kind: KindBilling, p: full}
	panel := &fakeSource{name: "panel", kind: KindPanel, p: fleet(6)}
	first := reading(t, nil, start, panel, bill)

	bill.p = &Partial{}
	inv := Collect(t.Context(), []Collector{panel, bill}, nil, func() time.Time { return start.Add(time.Hour) })
	other := SourceRef{System: SystemExtension, Instance: "org.x.shop/billing", ID: "9"}
	inv.Links = append(inv.Links, Link{Service: other, Server: keptRef("panel", "1"), Method: LinkExtension})
	Keep(inv, first, nil)
	if len(inv.Links) != 0 || len(inv.Known().Links) != 6 {
		t.Errorf("links %v, known %v", inv.Links, inv.Known().Links)
	}
}
