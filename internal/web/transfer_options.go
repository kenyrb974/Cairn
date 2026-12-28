package web

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/transfer"
)

const (
	maxRate = 10_000 // megabytes a second
	// maxAhead: what was checked today says little about next year.
	maxAhead = 60 * 24 * time.Hour
)

// copyOptions are what a person may ask of a copy, as typed.
type copyOptions struct {
	Skip    string
	Rate    string
	StartAt string
	Clear   bool // see transferForm.There
}

func typedOptions(f url.Values) copyOptions {
	return copyOptions{Skip: strings.TrimSpace(f.Get("skip")), Rate: strings.TrimSpace(f.Get("rate")), StartAt: strings.TrimSpace(f.Get("start_at")), Clear: f.Get("clear") == "1"}
}

// Any keeps the part of the form open.
func (o copyOptions) Any() bool {
	o.Clear = false // asked elsewhere in the form
	return o != copyOptions{}
}

func (s *Server) applyOptions(o copyOptions, t *store.Transfer) error {
	skip, err := transfer.ParseSkip(o.Skip)
	if err != nil {
		return errors.New("À laisser de côté : " + err.Error())
	}
	t.Skip, t.Clear = skip, o.Clear
	if o.Rate != "" {
		if t.Rate, err = strconv.Atoi(o.Rate); err != nil || t.Rate < 1 || t.Rate > maxRate {
			return errors.New("La vitesse maximale est un nombre entier de mégaoctets par seconde.")
		}
	}
	at, err := s.parseFormTime("Départ", o.StartAt)
	if err != nil {
		return err
	}
	if at.IsZero() {
		return nil
	}
	if now := s.Now(); at.Before(now.Add(-time.Minute)) || at.After(now.Add(maxAhead)) {
		return errors.New("Choisis un départ entre maintenant et dans 60 jours.")
	}
	t.StartAt = &at
	return nil
}

// Waits: the copy was asked for later.
func (r jobRow) Waits() bool {
	return r.State == store.JobQueued && r.NotBefore != nil && r.NotBefore.After(r.now)
}
