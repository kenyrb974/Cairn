package web

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/transfer"
)

// newsEvery is the least time between two messages about one copy of files:
// a short one says nothing between its start and its end.
const newsEvery = 10 * time.Minute

// tellStart says that a copy begins, or begins again.
func (m *moving) tellStart(ctx context.Context, src core.PlaceState) {
	title, lines := "copie de serveur commencée", []string{"De : " + m.t.FromName, "Vers : " + m.t.ToName, "Par : " + m.t.By}
	if m.again {
		title = "copie de serveur reprise"
	}
	if sizeKnown(src) {
		lines = append(lines, "Taille : "+transfer.Size(src.DiskUsed))
	}
	if n := m.databases(); n > 0 {
		lines = append(lines, fmt.Sprintf("Bases de données à copier : %d", n))
	}
	m.s.Alerts.Progress(ctx, title, lines, false)
}

func (m *moving) databases() int {
	n := len(m.t.Databases)
	if m.t.Postgres != nil {
		n++
	}
	return n
}

// did sums up a finished copy.
func (m *moving) did() []string {
	rep := m.report()
	lines := []string{fmt.Sprintf("Fichiers : %d identiques, %s", rep.Files, transfer.Size(rep.Bytes))}
	if rep.Sent != rep.Files {
		lines = append(lines, fmt.Sprintf("Envoyés : %d, %s ; les autres étaient déjà là", rep.Sent, transfer.Size(rep.SentBytes)))
	}
	if n := len(rep.Copied); n > 0 {
		lines = append(lines, fmt.Sprintf("Bases de données copiées : %d", n))
	}
	if n := rep.Alone(); n > 0 {
		lines = append(lines, fmt.Sprintf("Bases de données à copier toi-même : %d", n))
	}
	if rep.CheckedAt != nil {
		lines = append(lines, "Durée : "+lastingLabel(rep.CheckedAt.Sub(rep.StartedAt)))
	}
	return lines
}

// copyNews tells how far the files are, one quarter at a time.
type copyNews struct {
	now     func() time.Time
	tell    func(lines []string)
	total   int64
	first   int64 // counted when it began
	began   time.Time
	last    time.Time
	quarter int64 // told already
	sending sync.WaitGroup
}

func (m *moving) news(ctx context.Context, total int64) *copyNews {
	return &copyNews{now: m.s.Now, total: total, first: -1, tell: func(lines []string) {
		m.s.Alerts.Progress(ctx, "copie de serveur en cours", append([]string{"De : " + m.t.FromName, "Vers : " + m.t.ToName}, lines...), false)
	}}
}

// at is called while files go through: it must not wait for a channel.
func (c *copyNews) at(n int64) {
	now := c.now()
	if c.first < 0 {
		c.first, c.began, c.last = n, now, now
	}
	if c.total <= 0 || n >= c.total {
		return
	}
	q := n * 4 / c.total
	if q <= c.quarter || now.Sub(c.last) < newsEvery {
		return
	}
	c.quarter, c.last = q, now
	lines := []string{fmt.Sprintf("Fichiers : %d %%, %s sur %s", n*100/c.total, transfer.Size(n), transfer.Size(c.total))}
	if spent, sent := now.Sub(c.began), n-c.first; sent > 0 {
		speed := float64(sent) / spent.Seconds()
		lines = append(lines, "Vitesse : "+transfer.Size(int64(speed))+"/s",
			"Encore environ "+lastingLabel(time.Duration(float64(c.total-n)/speed*float64(time.Second))))
	}
	c.sending.Go(func() { c.tell(lines) })
}

// wait keeps the messages in order with what comes next.
func (c *copyNews) wait() { c.sending.Wait() }
