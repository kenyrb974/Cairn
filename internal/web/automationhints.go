package web

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/action"
	"github.com/kenyrb974/cairn/internal/automate"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

const (
	hintWindow   = 30 * 24 * time.Hour
	hintRestarts = 3 // by hand, of the same server
	hintStops    = 2 // with the memory almost full
	hintsPerKind = 3
)

// hintNow are the triggers tried on the last reading. The others would
// propose what may be wanted (a VM that is off) or what Cairn already tells.
var hintNow = []string{"node_down", "tunnel_down", "sold_memory", "sold_disk", "ports_used"}

// ruleHint is an automation that would have been useful, and why.
type ruleHint struct {
	Label, Why, URL string
}

// ruleHints compares what Cairn has seen with the rules in place. They are
// counts, not guesses of a model. A rule, even paused, ends its hint.
func (s *Server) ruleHints(r *http.Request, rules []automate.Rule, inv *core.Inventory) ([]ruleHint, error) {
	if inv == nil {
		return nil, nil
	}
	ctx, v := r.Context(), viewerOf(r)
	open := func(trigger, ref string) (automate.Trigger, bool) {
		t, ok := automate.TriggerByID(trigger)
		return t, ok && s.Automations.Offered(t) && v.CanRead(t.Perm) && !slices.ContainsFunc(rules, func(x automate.Rule) bool {
			return x.Trigger == trigger && (x.Target == "" || x.Target == ref)
		})
	}
	var out []ruleHint
	seen := map[string]bool{} // objects already named

	names := map[string]string{}
	for _, x := range inv.Servers {
		names[x.Ref.String()] = firstNonEmpty(x.Name, x.Ref.ID)
	}
	if t, ok := automate.ModelByID("redemarrage"); ok && v.CanRead(store.PermAudit) && maySeeRule(v, t) {
		restarts, err := s.restartsByHand(ctx)
		if err != nil {
			return nil, err
		}
		n := 0
		for _, x := range restarts {
			if _, ok := open(t.Trigger, x.ref); !ok || names[x.ref] == "" || n == hintsPerKind {
				continue
			}
			n++
			seen[x.ref] = true
			out = append(out, ruleHint{t.Name, fmt.Sprintf("« %s » a été redémarré %d fois à la main depuis Cairn en 30 jours.", names[x.ref], x.n), hintURL("modele", "redemarrage", x.ref)})
		}
	}
	if v.CanRead(store.PermInfra) {
		stops, err := s.recurring(ctx, hintWindow)
		if err != nil {
			return nil, err
		}
		n := 0
		for _, x := range stops {
			ref, trigger := x.Ref.String(), "machine_memory"
			if x.Kind == core.UsageServer {
				trigger = "server_memory"
			}
			if seen[ref] || n == hintsPerKind {
				continue
			}
			t, ok := open(trigger, ref)
			if !ok || x.MemoryFull < hintStops {
				if m, found := automate.ModelByID("rechute"); found && x.Kind == core.UsageServer && x.Often() && x.MemoryFull < hintStops && names[ref] != "" {
					if _, ok := open(m.Trigger, ref); ok {
						n++
						out = append(out, ruleHint{m.Name, fmt.Sprintf("« %s » s'est arrêté %d fois sans demande en 30 jours.", names[ref], x.Unexpected), hintURL("modele", "rechute", ref)})
					}
				}
				continue
			}
			n++
			out = append(out, ruleHint{t.Label, fmt.Sprintf("« %s » s'est arrêté %d fois avec sa mémoire presque pleine en 30 jours.", firstNonEmpty(x.Name, x.Ref.ID), x.MemoryFull), hintURL("quand", trigger, ref)})
		}
	}
	for _, id := range hintNow {
		t, ok := open(id, "")
		if !ok {
			continue
		}
		p, err := s.Automations.Preview(ctx, automate.Rule{Trigger: id, Threshold: t.Default}, nil, nil)
		if err != nil {
			return nil, err
		}
		var on []string
		for _, o := range p.Objects {
			if o.Match {
				on = append(on, o.Name)
			}
		}
		if len(on) > 0 {
			out = append(out, ruleHint{t.Label, fmt.Sprintf("C'est le cas en ce moment pour : %s.", shortList(on, 3)), hintURL("quand", id, "")})
		}
	}
	if _, ok := open(protocol.EventBackupFailed, ""); ok {
		n := 0
		for _, b := range inv.Backups {
			if b.Failed() {
				n++
			}
		}
		if m, found := automate.ModelByID("sauvegarde"); found && n > 0 && maySeeRule(v, m) {
			out = append(out, ruleHint{m.Name, fmt.Sprintf("%d sauvegarde(s) en échec à la dernière lecture.", n), hintURL("modele", "sauvegarde", "")})
		}
	}
	return out, nil
}

type countedRef struct {
	ref string
	n   int
}

// restartsByHand counts the restarts people asked for, by server. A
// customer is a person too.
func (s *Server) restartsByHand(ctx context.Context) ([]countedRef, error) {
	events, err := s.Store.ListAudit(ctx, store.AuditFilter{Since: s.Now().Add(-hintWindow), Step: store.StepDone})
	if err != nil {
		return nil, err
	}
	count := map[string]int{}
	for _, e := range events {
		if e.Action == string(action.Restart) && !strings.HasPrefix(e.Actor, "automation:") && !strings.HasPrefix(e.Actor, "extension:") {
			count[e.Target]++
		}
	}
	var out []countedRef
	for ref, n := range count {
		if n >= hintRestarts {
			out = append(out, countedRef{ref, n})
		}
	}
	slices.SortFunc(out, func(a, b countedRef) int { return cmp.Or(b.n-a.n, strings.Compare(a.ref, b.ref)) })
	return out, nil
}

func hintURL(key, id, ref string) string {
	q := url.Values{key: {id}}
	if ref != "" {
		q.Set("objet", ref)
	}
	return automationsPath + "/nouvelle?" + q.Encode()
}

func shortList(names []string, most int) string {
	out := strings.Join(names[:min(len(names), most)], ", ")
	if len(names) > most {
		out += fmt.Sprintf(" (+%d)", len(names)-most)
	}
	return out
}

// aimed limits a new rule to the object of the link, if it is one its
// trigger watches.
func (s *Server) aimed(r *http.Request, x automate.Rule, t automate.Trigger) (automate.Rule, error) {
	ref := r.URL.Query().Get("objet")
	if ref == "" || t.Event {
		return x, nil
	}
	objects, err := s.Automations.Objects(r.Context(), t)
	if err != nil {
		return x, err
	}
	if slices.ContainsFunc(objects, func(o automate.Object) bool { return o.Ref == ref }) {
		x.Target = ref
	}
	return x, nil
}
