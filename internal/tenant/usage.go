package tenant

import (
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/metrics"
)

// Usage is what the server of a service consumes. The console prepares it
// after each measure, for the customers who have an account: the portal never
// reads the measures themselves, which name every machine.
type Usage struct {
	Customer string    `bson:"customer"`
	Service  string    `bson:"service"` // Service.ID
	At       time.Time `bson:"at"`

	// Shares are percentages; nil when the panel does not say, or when the
	// server has no limit.
	CPU         *float64 `bson:"cpu,omitempty"`
	Memory      *float64 `bson:"memory,omitempty"`
	Disk        *float64 `bson:"disk,omitempty"`
	MemoryUsed  int64    `bson:"memory_used,omitempty"`
	MemoryTotal int64    `bson:"memory_total,omitempty"`
	DiskUsed    int64    `bson:"disk_used,omitempty"`
	DiskTotal   int64    `bson:"disk_total,omitempty"`

	// Players are nil unless the hoster counts them and shows it.
	Players    *float64 `bson:"players,omitempty"`
	PlayersMax int      `bson:"players_max,omitempty"`

	// Server is a hash of the one measured: curves of another are never
	// kept from one round to the next.
	Server    string       `bson:"server,omitempty"`
	Curves    []UsageCurve `bson:"curves"` // one for each of UsagePeriods
	ExpiresAt time.Time    `bson:"expires_at"`
}

// CountsPlayers is true when they were counted now, or over a period.
func (u Usage) CountsPlayers() bool {
	return u.Players != nil || slices.ContainsFunc(u.Curves, func(c UsageCurve) bool {
		return slices.ContainsFunc(c.Points, func(p metrics.Point) bool { return p.Players != nil })
	})
}

// UsageCurve is a stretch of time, without a point where nothing was measured.
type UsageCurve struct {
	Period string          `bson:"period"`
	Start  time.Time       `bson:"start"`
	Points []metrics.Point `bson:"points"`
	Made   time.Time       `bson:"made,omitempty"`
}

type UsagePeriod struct {
	Key           string
	Length, Slice time.Duration
	Hourly        bool // made from the averages of each hour
}

var UsagePeriods = []UsagePeriod{
	{"24h", 24 * time.Hour, 30 * time.Minute, false},
	{"7d", 7 * 24 * time.Hour, 4 * time.Hour, true},
	{"30d", 30 * 24 * time.Hour, 12 * time.Hour, true},
	{"1y", 52 * 7 * 24 * time.Hour, 7 * 24 * time.Hour, true},
}

// UsageTTL: what the console has not measured for a day is no longer shown.
const UsageTTL = 24 * time.Hour

// Start of the period that ends now, on a whole slice.
func (p UsagePeriod) Start(now time.Time) time.Time {
	return now.UTC().Truncate(p.Slice).Add(p.Slice - p.Length)
}

// Curve is nil when there is none for this period.
func (u Usage) Curve(period string) *UsageCurve {
	for i := range u.Curves {
		if u.Curves[i].Period == period {
			return &u.Curves[i]
		}
	}
	return nil
}
