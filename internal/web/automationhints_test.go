package web

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/automate"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/store"
)

func TestRuleHints(t *testing.T) {
	s, st, _, h := liveServer(t)
	withAutomations(t, s, st)
	s.loginLimiter = newLimiter(1000, 1000)
	ctx := context.Background()
	inv := must(st.LatestInventory(ctx))
	restarted, fell := inv.Servers[0], inv.Servers[1]
	s.Automations.Metrics = automate.UsageMetrics
	s.Automations.Samples = func(context.Context) ([]automate.Sample, error) {
		var out []automate.Sample
		for _, x := range inv.Servers[:2] {
			out = append(out, automate.Sample{Ref: x.Ref.String(), Name: x.Name, Metric: "server_memory_percent", Value: 50, At: s.Now(), Server: true})
		}
		return out, nil
	}
	restart := func(ref string, n int, actor string, ago time.Duration) {
		for i := range n {
			if err := st.AppendAudit(ctx, store.AuditEvent{Time: s.Now().Add(-ago - time.Duration(i)*time.Hour), Actor: actor, Action: "restart", Target: ref, Step: store.StepDone, OpID: fmt.Sprint(actor, ref, ago, i)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	restart(restarted.Ref.String(), 2, "ops", time.Hour)
	restart(restarted.Ref.String(), 5, "automation:x", time.Hour)
	restart(restarted.Ref.String(), 5, "ops", 40*24*time.Hour)
	full, low := 97.0, 20.0
	for i, m := range []*float64{&full, &full, &low} {
		at := s.Now().Add(-time.Duration(i+1) * 24 * time.Hour)
		if err := st.SaveStops(ctx, []metrics.Stop{{Ref: fell.Ref, Kind: core.UsageServer, Name: fell.Name, From: at, Seen: at.Add(time.Minute), Started: at.Add(time.Minute), Memory: m, Cause: core.StopUnexpected}}); err != nil {
			t.Fatal(err)
		}
	}
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	_, body := b.get(automationsPath)
	if strings.Contains(body, "à la main depuis Cairn") {
		t.Error("two restarts, those of an automation or old ones are enough")
	}
	fallen := "arrêté 2 fois avec sa mémoire presque pleine"
	hasTexts(t, "hints", body, "Proposées d'après ce que Cairn a vu", fallen)

	restart(restarted.Ref.String(), 1, "client:a", 2*time.Hour)
	_, body = b.get(automationsPath)
	hasTexts(t, "hints", body, fmt.Sprintf("« %s » a été redémarré 3 fois à la main", restarted.Name))
	link := hintURL("modele", "redemarrage", restarted.Ref.String())
	hasTexts(t, "link", body, strings.ReplaceAll(link, "&", "&amp;"))
	if _, form := b.get(link); !strings.Contains(form, `value="`+restarted.Ref.String()+`" selected`) {
		t.Error("the form is not limited to the server")
	}
	if _, form := b.get(hintURL("quand", "server_memory", "nope:x:1")); strings.Contains(form, "nope:x:1") {
		t.Error("an unknown object is accepted from the address")
	}

	// A role without the audit log does not learn who was restarted.
	other := loginAs(t, st, h, "infra", store.RoleInfra)
	if _, body := other.get(automationsPath); strings.Contains(body, "à la main depuis Cairn") || !strings.Contains(body, fallen) {
		t.Error("the audit log leaks, or the measures are hidden")
	}

	// A paused rule ends the hint of its object, and only that one.
	if err := st.SaveAutomationRule(ctx, automate.Rule{ID: "a", Name: "A", Trigger: "server_memory", Threshold: 95, Mode: automate.Off, Target: fell.Ref.String()}); err != nil {
		t.Fatal(err)
	}
	if _, body = b.get(automationsPath); strings.Contains(body, fallen) || !strings.Contains(body, "à la main depuis Cairn") {
		t.Error("a rule does not end its hint, or ends another")
	}
}

// Stops with no known reason lead to the model that saves the server.
func TestHintOfStops(t *testing.T) {
	s, st, _, h := liveServer(t)
	withAutomations(t, s, st)
	fell := must(st.LatestInventory(t.Context())).Servers[1]
	s.Automations.Metrics = automate.UsageMetrics
	s.Automations.Samples = func(context.Context) ([]automate.Sample, error) {
		return []automate.Sample{{Ref: fell.Ref.String(), Name: fell.Name, Metric: "server_stops", Value: 1, At: s.Now(), Server: true}}, nil
	}
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	text := "arrêté 3 fois sans demande en 30 jours"
	for i := range 3 {
		if _, body := b.get(automationsPath); strings.Contains(body, "sans demande en 30 jours") {
			t.Errorf("proposed after %d stops", i)
		}
		at := s.Now().Add(-time.Duration(i+1) * 24 * time.Hour)
		if err := st.SaveStops(t.Context(), []metrics.Stop{{Ref: fell.Ref, Kind: core.UsageServer, Name: fell.Name, From: at, Seen: at.Add(time.Minute), Started: at.Add(time.Minute), Cause: core.StopUnexpected}}); err != nil {
			t.Fatal(err)
		}
	}
	_, body := b.get(automationsPath)
	hasTexts(t, "hint", body, text)
	if _, form := b.get(hintURL("modele", "rechute", fell.Ref.String())); !strings.Contains(form, `value="`+fell.Ref.String()+`" selected`) || !strings.Contains(form, `value="server.backup"`) {
		t.Error("the form is not ready")
	}
	if err := st.SaveAutomationRule(t.Context(), automate.Rule{ID: "a", Name: "A", Trigger: "server_stops", Threshold: 3, Mode: automate.Off}); err != nil {
		t.Fatal(err)
	}
	if _, body = b.get(automationsPath); strings.Contains(body, text) {
		t.Error("a rule on stops does not end the hint")
	}
}
