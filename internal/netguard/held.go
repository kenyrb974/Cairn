package netguard

import (
	"slices"
	"strings"
	"time"
)

// Hold is who had an address, or a port published on a private address of the
// machine, and when. Docker gives the address of a container that left to the
// next one, and a refusal may be a day old.
type Hold struct {
	Key    string    `json:"key"`
	Name   string    `json:"name"`
	Inside uint16    `json:"inside,omitempty"` // of a published port
	Since  time.Time `json:"since"`
	Until  time.Time `json:"until"` // last time it was seen there
}

const (
	heldFor = refusedFor + time.Hour
	maxHeld = 10000
)

// holds are those of this very moment.
func (s *Seen) holds() (out []Hold) {
	for _, c := range s.Containers {
		for _, a := range c.Addresses {
			out = append(out, Hold{a.String(), c.Name, 0, s.At, s.At})
		}
		for _, p := range c.Ports {
			out = append(out, Hold{p.key(), c.Name, p.Inside, s.At, s.At})
		}
	}
	return out
}

func (h Hold) same(x Hold) bool { return h.Name == x.Name && h.Inside == x.Inside }

// remember goes on from the list before. Where one container took the place of
// another between two lists, that time belongs to neither.
func (s *Seen) remember(last Seen) {
	gap := s.At.Sub(last.At)
	near := gap >= 0 && gap <= SeenFor // else anybody may have come and gone
	before, current := map[string]bool{}, map[string]bool{}
	for _, h := range last.holds() {
		before[h.Key] = true
	}
	holds := s.holds()
	for _, h := range holds {
		current[h.Key] = true
	}
	latest := map[string]int{} // in s.Held
	s.Held = nil
	for _, h := range last.Held {
		if s.At.Sub(h.Until) > heldFor {
			continue
		}
		if i, ok := latest[h.Key]; !ok || !h.Until.Before(s.Held[i].Until) {
			latest[h.Key] = len(s.Held)
		}
		s.Held = append(s.Held, h)
	}
	if near {
		for key, i := range latest {
			if before[key] && !current[key] { // it has just left
				s.Held[i].Until = s.At
			}
		}
	}
	for _, h := range holds {
		i, known := latest[h.Key]
		if known {
			if idle := s.At.Sub(s.Held[i].Until); s.Held[i].same(h) && idle >= 0 && idle <= SeenFor {
				s.Held[i].Until = s.At
				continue
			}
		}
		if near && !before[h.Key] { // nobody was there: it came since
			h.Since = last.At
		}
		s.Held = append(s.Held, h)
	}
	slices.SortStableFunc(s.Held, func(a, b Hold) int {
		if n := a.Until.Compare(b.Until); n != 0 {
			return n
		}
		return strings.Compare(a.Key, b.Key)
	})
	s.Held = s.Held[max(0, len(s.Held)-maxHeld):]
}

type holders map[string][]Hold

func (s *Seen) holders() holders {
	out, current := holders{}, map[string]Hold{}
	for _, h := range s.holds() {
		current[h.Key] = h
	}
	for _, h := range s.Held {
		if c, ok := current[h.Key]; ok && c.same(h) && h.Until.Equal(s.At) {
			h.Until = s.At.Add(SeenFor) // still there, for as long as the guard believes the list
		}
		out[h.Key] = append(out[h.Key], h)
	}
	return out
}

// at tells who had a key. The firewall counts in whole seconds: when two
// containers had it around that time, nobody can tell.
func (m holders) at(key string, when time.Time) (Hold, bool) {
	var found Hold
	ok := false
	for _, h := range m[key] {
		if when.Add(time.Second).Before(h.Since) || when.Add(-time.Second).After(h.Until) {
			continue
		}
		if ok && !found.same(h) {
			return Hold{}, false
		}
		found, ok = h, true
	}
	return found, ok
}
