package tenant

import (
	"errors"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/metrics"
)

// What a customer may be warned about.
const (
	AlertCPU    = "cpu"
	AlertMemory = "memory"
	AlertDisk   = "disk"
)

var AlertKinds = []string{AlertCPU, AlertMemory, AlertDisk}

// UsageAlert holds the percentages from which someone wants to be warned
// about a service, by kind.
type UsageAlert struct {
	Service string         `bson:"service"` // Service.ID
	Limits  map[string]int `bson:"limits"`
}

// UsageAlarm is a limit that was passed. The portal alone writes them.
type UsageAlarm struct {
	Service string     `bson:"service"`
	What    string     `bson:"what"`
	Limit   int        `bson:"limit"`
	Since   time.Time  `bson:"since"`
	Until   *time.Time `bson:"until,omitempty"` // nil: still above
}

const (
	MinLimit, MaxLimit = 10, 100
	maxAlerts          = 100 // services
	maxAlarms          = 50
	alarmTTL           = 30 * 24 * time.Hour
	alarmMargin        = 5 // points under the limit before it is over
	usageFresh         = 30 * time.Minute
)

var (
	ErrLimit  = errors.New("Seuil : un nombre entre 10 et 100, ou rien")
	ErrAlerts = errors.New("Alertes : trop de services suivis, retirez-en un")
)

// SetAlert replaces the limits of a service; none removes it.
func SetAlert(list []UsageAlert, a UsageAlert) ([]UsageAlert, error) {
	for _, n := range a.Limits {
		if n < MinLimit || n > MaxLimit {
			return nil, ErrLimit
		}
	}
	list = slices.DeleteFunc(slices.Clone(list), func(x UsageAlert) bool { return x.Service == a.Service })
	if len(a.Limits) == 0 {
		return list, nil
	}
	if len(list) >= maxAlerts {
		return nil, ErrAlerts
	}
	return append(list, a), nil
}

// AlertOf gives the limits of a service.
func (a Account) AlertOf(service string) map[string]int {
	for _, x := range a.UsageAlerts {
		if x.Service == service {
			return x.Limits
		}
	}
	return nil
}

// level tells whether a measure is above or under. The processor and the
// memory must stay above for two slices of the last day in a row, half an
// hour at least: a server that starts is no news.
func (u Usage) level(what string, limit float64) (above, under bool) {
	if what == AlertDisk {
		return u.Disk != nil && *u.Disk >= limit, u.Disk != nil && *u.Disk < limit-alarmMargin
	}
	p := UsagePeriods[0]
	c := u.Curve(p.Key)
	if c == nil || len(c.Points) < 2 {
		return false, false
	}
	of := func(x metrics.Point) *metrics.Value {
		if what == AlertCPU {
			return x.CPU
		}
		return x.Memory
	}
	last, before := c.Points[len(c.Points)-1], c.Points[len(c.Points)-2]
	a, b := of(before), of(last)
	if a == nil || b == nil || last.At.Sub(before.At) != p.Slice {
		return false, false
	}
	return a.Avg >= limit && b.Avg >= limit, a.Avg < limit-alarmMargin && b.Avg < limit-alarmMargin
}

// NextAlarms compares what an account asked for with the last measures of the
// services it may see. Without a fresh measure nothing changes.
func (a Account) NextAlarms(usage map[string]Usage, now time.Time) (out []UsageAlarm, changed bool) {
	for _, x := range a.UsageAlarms {
		if x.Until == nil {
			limit, asked := a.AlertOf(x.Service)[x.What]
			u, seen := usage[x.Service]
			_, under := u.level(x.What, float64(limit))
			if !asked || limit != x.Limit || seen && under && now.Sub(u.At) < usageFresh {
				x.Until, changed = &now, true
			} else if !seen && now.Sub(x.Since) >= alarmTTL {
				// Gone for good. Before that it may be a source that is down,
				// and closing then would warn again when it is back.
				changed = true
				continue
			}
		} else if now.Sub(*x.Until) >= alarmTTL {
			changed = true
			continue
		}
		out = append(out, x)
	}
	for _, alert := range a.UsageAlerts {
		u, seen := usage[alert.Service]
		if !seen || now.Sub(u.At) >= usageFresh {
			continue
		}
		for _, what := range AlertKinds {
			limit, asked := alert.Limits[what]
			if !asked || slices.ContainsFunc(out, func(x UsageAlarm) bool { return x.Service == alert.Service && x.What == what && x.Until == nil }) {
				continue
			}
			if above, _ := u.level(what, float64(limit)); above {
				out, changed = append(out, UsageAlarm{Service: alert.Service, What: what, Limit: limit, Since: now}), true
			}
		}
	}
	return out[max(0, len(out)-maxAlarms):], changed
}
