package alert

import (
	"context"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

type eventLog struct{ events []Event }

func (r *eventLog) Name() string                          { return "rec" }
func (r *eventLog) Wants(Kind) bool                       { return true }
func (r *eventLog) Send(_ context.Context, e Event) error { r.events = append(r.events, e); return nil }

// While a source is down its anomalies cannot be checked: they must not be
// announced as resolved, nor as new when the source comes back.
func TestOutageDoesNotResolveAnomalies(t *testing.T) {
	svc := core.SourceRef{System: "clientxcms", Instance: "main", ID: "1"}
	srv := core.SourceRef{System: "pterodactyl", Instance: "eu", ID: "9"}
	full := &core.Inventory{
		Sources:  []core.SourceInfo{{Name: "main", System: "clientxcms", Kind: core.KindBilling, OK: true}, {Name: "eu", System: "pterodactyl", Kind: core.KindPanel, OK: true}},
		Services: []core.Service{{Ref: svc, Status: core.StatusSuspended}},
		Servers:  []core.Server{{Ref: srv}},
		Links:    []core.Link{{Service: svc, Server: srv, Method: core.LinkExternalID}},
	}
	down := &core.Inventory{
		Sources:  []core.SourceInfo{full.Sources[0], {Name: "eu", System: "pterodactyl", Kind: core.KindPanel}},
		Services: full.Services,
		Errors:   []core.CollectError{{Source: "eu", Err: "timeout"}},
	}
	rec := &eventLog{}
	m := &Monitor{Notifiers: []Notifier{rec}, Now: time.Now}
	ctx := context.Background()
	m.Inventory(ctx, full)
	m.Inventory(ctx, down)
	m.Inventory(ctx, full)
	drifts := 0
	for _, e := range rec.events {
		if e.Kind == KindDrift {
			drifts++
			if e.Resolved {
				t.Errorf("announced as resolved during an outage: %+v", e)
			}
		}
	}
	if drifts != 1 {
		t.Errorf("%d drift alerts, want 1", drifts)
	}
	fixed := *full
	fixed.Services = []core.Service{{Ref: svc, Status: core.StatusActive}}
	m.Inventory(ctx, &fixed)
	if last := rec.events[len(rec.events)-1]; last.Kind != KindDrift || !last.Resolved {
		t.Errorf("a real fix must be announced, got %+v", last)
	}
}
