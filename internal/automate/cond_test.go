package automate

import (
	"context"
	"github.com/kenyrb974/cairn/internal/store"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

func TestConditionsOnMeasures(t *testing.T) {
	b := newBench(t)
	b.rule(Rule{Trigger: "machine_memory", Threshold: 90, Channels: []string{"mail"}, Conds: []Cond{{"ge:cpu_percent", "80"}, {"name_not", "test"}}})
	look := func(cpu float64) {
		b.now = b.now.Add(5 * time.Minute)
		b.samples = []Sample{
			{Ref: "n1", Name: "n1", Metric: "memory_percent", Value: 95, At: b.now}, {Ref: "n1", Name: "n1", Metric: "cpu_percent", Value: cpu, At: b.now},
			{Ref: "n2", Name: "test-2", Metric: "memory_percent", Value: 95, At: b.now}, {Ref: "n2", Name: "test-2", Metric: "cpu_percent", Value: 99, At: b.now},
			{Ref: "n3", Name: "n3", Metric: "memory_percent", Value: 95, At: b.now}, // CPU unknown: not met
		}
		b.e.Pass(context.Background())
	}
	look(20)
	b.want()
	look(85) // the memory never went down: told as soon as both are true
	b.want("mail|Règle|n1 : mémoire 95 % (seuil 90 %), depuis 5 min")
	look(20)
	look(85)
	b.want() // still the same problem
}

func TestConditionsOnEvents(t *testing.T) {
	b := newBench(t)
	b.inv = &core.Inventory{CollectedAt: b.now, Sources: []core.SourceInfo{{Name: "eu", OK: false}}}
	ch := []string{"mail"}
	b.rule(Rule{ID: "a", Name: "Seule", Trigger: protocol.EventServerDeleted, Channels: ch, Conds: []Cond{{"unless:source_down", ""}}})
	b.rule(Rule{ID: "b", Name: "Série", Trigger: protocol.EventServerDeleted, Channels: ch, Conds: []Cond{{"count_ge", "2"}}})
	b.rule(Rule{ID: "c", Name: "Une", Trigger: protocol.EventServerDeleted, Channels: ch, Any: true, Conds: []Cond{{"name_has", "VIP"}, {"while:source_down", ""}}})
	b.e.Publish(event(protocol.EventServerDeleted, `{"ref":"p:eu:1","name":"a"}`))
	b.e.Pass(context.Background())
	b.want("mail|Une|a")
	b.inv = &core.Inventory{CollectedAt: b.now, Sources: []core.SourceInfo{{Name: "eu", OK: true}}}
	b.e.Publish(event(protocol.EventInventoryUpdated, `{}`), event(protocol.EventServerDeleted, `{"ref":"p:eu:2","name":"b"}`), event(protocol.EventServerDeleted, `{"ref":"p:eu:3","name":"vip-c"}`))
	b.e.Pass(context.Background())
	b.want("mail|Seule|b/vip-c", "mail|Série|b/vip-c", "mail|Une|vip-c")
}

func TestConditionsRefused(t *testing.T) {
	seven := make([]Cond, 7)
	for i := range seven {
		seven[i] = Cond{"name_has", "x"}
	}
	for name, c := range map[string][]Cond{"unknown": {{"rm", ""}}, "no text": {{"name_has", " "}}, "not a number": {{"count_ge", "beaucoup"}}, "zero": {{"count_ge", "0"}}, "NaN": {{"count_ge", "NaN"}},
		"measure without machine": {{"ge:cpu_percent", "80"}}, "too many": seven} {
		r := Rule{Name: "x", Mode: On, Trigger: protocol.EventServerDeleted, Conds: c}
		if r.Check() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for _, m := range Models {
		r, ok := ModelByID(m.ID)
		if err := r.Check(); !ok || err != nil {
			t.Errorf("model %s: %v", m.ID, err)
		}
	}
}

// Who may not read the services must not read the name of the one a rule acts
// on.
func TestPermsCountTheTargetsOfSteps(t *testing.T) {
	r := Rule{Trigger: "node_down"}
	if got := r.Perms(); len(got) != 1 {
		t.Fatalf("%v", got)
	}
	r.Else = []Step{{Do: DoSuspend, Target: "clientxcms:main:1"}}
	if got := r.Perms(); len(got) != 2 || got[1] != store.PermCustomers {
		t.Errorf("%v", got)
	}
}
