// Package growth follows how many customers and services a hoster has,
// month after month: who came, who left, how long they stay.
//
// It lives on marks: one per month and per billing source, holding only
// identifiers and dates, no name and no address. Inventories cannot do the
// job alone, because most installations delete them after some weeks.
package growth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// Item is a customer or a service that was live. Since is when it started,
// as the source said; zero: unknown.
type Item struct {
	ID    string    `json:"id" bson:"id"`
	Since time.Time `json:"since,omitzero" bson:"since,omitempty"`
}

// Mark is the last good reading of one source in one month.
type Mark struct {
	Month     string    `json:"month" bson:"month"`   // "2026-12"
	Source    string    `json:"source" bson:"source"` // "clientxcms:main"
	TakenAt   time.Time `json:"taken_at" bson:"taken_at"`
	Customers []Item    `json:"customers" bson:"customers"` // with at least one live service
	Services  []Item    `json:"services" bson:"services"`   // live
}

// Store keeps the marks.
type Store interface {
	GrowthMarks(ctx context.Context) ([]Mark, error) // oldest month first
	// SaveGrowthMark replaces the mark of the same month and source.
	SaveGrowthMark(ctx context.Context, m Mark) error
}

const monthLayout = "2006-01"

// MonthKey names the month of t in the business time zone.
func MonthKey(t time.Time, loc *time.Location) string { return t.In(loc).Format(monthLayout) }

func parseMonth(key string) time.Time {
	t, _ := time.Parse(monthLayout, key)
	return t
}

// Live: the customer still has it. A suspended service is not lost yet.
func Live(st core.ServiceStatus) bool {
	return st == core.StatusActive || st == core.StatusSuspended
}

func counted(k core.Kind) bool { return k == core.KindBilling || k == core.KindManual }

func sourceKey(system, name string) string { return system + ":" + name }

// Sources lists the sources of an inventory that sell something, read or
// not.
func Sources(inv *core.Inventory) []string {
	var out []string
	for _, s := range inv.Sources {
		if counted(s.Kind) {
			out = append(out, sourceKey(s.System, s.Name))
		}
	}
	return out
}

// Marks reduces an inventory to one mark per billing source. A source that
// failed gives none: its last good reading stays.
func Marks(inv *core.Inventory, loc *time.Location) []Mark {
	byEmail := map[string]string{} // source + e-mail -> native id
	for _, c := range inv.Customers {
		if c.Email != "" {
			byEmail[emailKey(c.Ref, c.Email)] = c.Ref.ID
		}
	}
	marks := map[string]*Mark{}
	var order []string
	for _, s := range inv.Sources {
		if key := sourceKey(s.System, s.Name); counted(s.Kind) && s.OK && marks[key] == nil {
			marks[key] = &Mark{Month: MonthKey(inv.CollectedAt, loc), Source: key, TakenAt: inv.CollectedAt}
			order = append(order, key)
		}
	}
	type customer struct {
		since time.Time
		live  bool
	}
	customers := map[string]map[string]*customer{}
	for _, sv := range inv.Services {
		key := sourceKey(sv.Ref.System, sv.Ref.Instance)
		m := marks[key]
		if m == nil {
			continue
		}
		live := Live(sv.Status)
		if live {
			m.Services = append(m.Services, Item{sv.Ref.ID, sv.CreatedAt})
		}
		if customers[key] == nil {
			customers[key] = map[string]*customer{}
		}
		id := customerID(sv, byEmail)
		c := customers[key][id]
		if c == nil {
			c = &customer{}
			customers[key][id] = c
		}
		c.live = c.live || live
		c.since = earliest(c.since, sv.CreatedAt) // an older, stopped service counts too
	}
	out := make([]Mark, 0, len(order))
	for _, key := range order {
		m := marks[key]
		for id, c := range customers[key] {
			if c.live {
				m.Customers = append(m.Customers, Item{id, c.since})
			}
		}
		byID := func(a, b Item) int { return strings.Compare(a.ID, b.ID) }
		slices.SortFunc(m.Customers, byID)
		slices.SortFunc(m.Services, byID)
		out = append(out, *m)
	}
	return out
}

func emailKey(r core.SourceRef, email string) string {
	return sourceKey(r.System, r.Instance) + " " + strings.ToLower(strings.TrimSpace(email))
}

// customerID is the native id of the customer. Without one, the e-mail is
// hashed: marks are kept for years and must not hold addresses.
func customerID(sv core.Service, byEmail map[string]string) string {
	if sv.CustomerID != "" {
		return sv.CustomerID
	}
	if sv.CustomerRef != "" {
		// The customer of a typed service may live in another source.
		return strings.TrimPrefix(sv.CustomerRef, sourceKey(sv.Ref.System, sv.Ref.Instance)+":")
	}
	key := emailKey(sv.Ref, sv.CustomerEmail)
	if id := byEmail[key]; id != "" {
		return id
	}
	if sv.CustomerEmail == "" {
		return "service-" + sv.Ref.ID
	}
	sum := sha256.Sum256([]byte(key))
	return "mail-" + hex.EncodeToString(sum[:8])
}

func earliest(a, b time.Time) time.Time {
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}
