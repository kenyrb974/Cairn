package web

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
)

// usageWatcher finds the machines to watch, for the pages and the alerts.
// Nil when the store keeps no measures.
func (s *Server) usageWatcher() *metrics.Watcher {
	s.watchOnce.Do(func() {
		if ms, ok := s.Store.(metrics.Store); ok {
			s.watcher = &metrics.Watcher{Store: ms, Now: s.Now, Limits: s.usageLimits}
		}
	})
	return s.watcher
}

func (s *Server) usageLimits() metrics.LimitSet {
	if s.Settings == nil {
		return metrics.LimitSet{All: metrics.DefaultLimits}
	}
	return s.Settings.State().LimitSet()
}

// usageWarnings are those a page shows. A failure hides them, not the
// measures.
func (s *Server) usageWarnings(r *http.Request) []metrics.Warning {
	w := s.usageWatcher()
	if w == nil {
		return nil
	}
	list, err := w.Warnings(r.Context())
	if err != nil {
		s.Logf("mesures : machines à surveiller : %v", err)
	}
	return list
}

// measured tells whether a machine has a performance page.
func (s *Server) measured(r *http.Request, ref core.SourceRef) bool {
	ms, ok := s.Store.(metrics.Store)
	if !ok {
		return false
	}
	list, err := ms.UsageNow(r.Context(), s.Now().Add(-metrics.KeepRecent))
	return err == nil && slices.ContainsFunc(list, func(x metrics.Sample) bool { return x.Ref == ref })
}

func warningsOf(list []metrics.Warning, x metrics.Sample) []metrics.Warning {
	out := []metrics.Warning{}
	for _, w := range list {
		if w.Ref == x.Ref {
			out = append(out, w)
		}
	}
	return out
}

// AlertUsage looks at the measures and tells the channels what changed.
// `cairn web` calls it after each measure.
func (s *Server) AlertUsage(ctx context.Context) {
	s.alertStops(ctx)
	w := s.usageWatcher()
	if w == nil || !s.Alerts.Enabled() {
		return
	}
	list, measured, err := w.Look(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.Logf("mesures : machines à surveiller : %v", err)
		}
		return
	}
	recent, err := w.Store.UsageNow(ctx, s.Now().Add(-metrics.KeepRecent))
	if err != nil {
		return
	}
	known := map[string]bool{}
	for _, x := range recent {
		known[x.Ref.String()] = true
	}
	current := map[string]string{}
	for _, x := range list {
		if x.Kind != core.UsageServer { // one that uses all it was sold is not an outage
			current[x.Key()] = s.warningText(x)
		}
	}
	for _, x := range recent {
		if s.faultsKnown(x) {
			for _, f := range x.Faults {
				current[faultKey(x.Ref, f)] = faultText(x, f)
			}
		}
	}
	agents, read := s.agentAlerts(ctx, current)
	guards, guardsRead := s.netguardAlerts(ctx, current)
	hasAgent := map[string]bool{}
	for _, a := range agents {
		hasAgent[a.Machine.String()] = true
	}
	s.Alerts.Capacity(ctx, current, func(key string) (over, tell bool) {
		what, ref, _ := strings.Cut(key, ":")
		if what == faultWhat {
			return s.faultOver(recent, key)
		}
		if what == silentWhat {
			a, active := agents[ref]
			return read && !(active && silentSince(a, s.Now())), active
		}
		if what == netguardWhat {
			_, still := current[key]
			return guardsRead && !still, guards[ref]
		}
		if what == healthWhat {
			id, key, _ := strings.Cut(ref, ":")
			a, active := agents[id]
			if !active {
				return read, false
			}
			return healthOver(a, key, s.Now())
		}
		// A machine gone for good, or no longer watched, is dropped without a word.
		watched := s.usageLimits().For(ref).Of(what) > 0
		if what == metrics.CPUHot || what == metrics.DiskHot {
			// The machine may still be measured, but not its temperature.
			return read && (measured[key] || !hasAgent[ref] || !watched), measured[key] && watched
		}
		return measured[ref] || !known[ref] || !watched, measured[ref] && watched
	})
}

// faultWhat starts the key of the alert about the hardware of a machine: its
// reference, the kind of the fault and the part follow.
const faultWhat = "fault"

func faultKey(ref core.SourceRef, f core.Fault) string {
	return faultWhat + ":" + ref.String() + ":" + f.Kind + ":" + f.Part
}

// faultsKnown tells whether the hardware was asked a moment ago.
func (s *Server) faultsKnown(x metrics.Sample) bool {
	return x.Checked && s.Now().Sub(x.At) <= 3*metrics.Every
}

// faultOver: a device that stopped answering says nothing of its repair.
func (s *Server) faultOver(recent []metrics.Sample, key string) (over, tell bool) {
	for _, x := range recent {
		if strings.HasPrefix(key, faultWhat+":"+x.Ref.String()+":") {
			known := s.faultsKnown(x)
			return known, known
		}
	}
	return true, false // not measured for days
}

var faultLabels = map[string]string{
	core.FaultPower:       "Alimentation en panne",
	core.FaultFan:         "Ventilateur en panne",
	core.FaultTemperature: "Température anormale",
	core.FaultDisk:        "Disque en panne",
	core.FaultMemory:      "Mémoire en panne",
	core.FaultCPU:         "Processeur en panne",
	core.FaultBattery:     "Batterie à remplacer ou presque vide",
	core.FaultOutage:      "Coupure de courant : sur batterie",
}

func faultLabel(kind string) string {
	return firstNonEmpty(faultLabels[kind], "Panne matérielle")
}

func faultText(x metrics.Sample, f core.Fault) string {
	text := firstNonEmpty(x.Name, x.Ref.ID) + " : " + strings.ToLower(faultLabel(f.Kind)[:1]) + faultLabel(f.Kind)[1:]
	if f.Part != "" {
		text += " (" + f.Part + ")"
	}
	return text
}

func (s *Server) warningText(w metrics.Warning) string {
	name := firstNonEmpty(w.Name, w.Ref.ID)
	if w.Host != "" {
		name += " (" + w.Host + ")"
	}
	switch v := pctText(w.Value); w.What {
	case metrics.CPUHot:
		return fmt.Sprintf("%s : processeur à %s", name, celsiusText(w.Celsius))
	case metrics.DiskHot:
		return fmt.Sprintf("%s : disque à %s", name, celsiusText(w.Celsius))
	case metrics.DiskFull:
		return fmt.Sprintf("%s : disque plein vers le %s à ce rythme, %s aujourd'hui", name, s.fmtTime(w.FullAt, "02/01/2006"), v)
	case metrics.CPUFull:
		return fmt.Sprintf("%s : processeur à %d %% vers le %s à ce rythme, %s en moyenne cette semaine", name, w.Limit, s.fmtTime(w.FullAt, "02/01/2006"), v)
	case metrics.MemoryFull:
		return fmt.Sprintf("%s : mémoire à %d %% vers le %s à ce rythme, %s en moyenne cette semaine", name, w.Limit, s.fmtTime(w.FullAt, "02/01/2006"), v)
	case metrics.DiskHigh:
		return fmt.Sprintf("%s : disque rempli à %s", name, v)
	case metrics.MemoryHigh:
		return fmt.Sprintf("%s : mémoire à %s en moyenne depuis une heure", name, v)
	default:
		return fmt.Sprintf("%s : processeur à %s en moyenne depuis une heure", name, v)
	}
}
