package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// TestSessionsOnTwoCairn: what one opens or closes counts on the other,
// and nothing that opens a session is in the database.
func TestSessionsOnTwoCairn(t *testing.T) {
	s, st, _, h := liveServer(t)
	other := &Server{Store: st, Settings: s.Settings, Loc: s.Loc, Now: s.Now, Logf: t.Logf, StaleAfter: s.StaleAfter}
	h2 := handler(t, other)
	a := loginAs(t, st, h, "keny")
	b := &browser{t: t, h: h2, cookie: a.cookie}
	open := func(b *browser) bool { res, _ := b.get("/compte"); return res.StatusCode == http.StatusOK }
	if !open(b) {
		t.Fatal("signed out by the other Cairn")
	}
	list, _ := st.ConsoleSessionsFrom(t.Context(), "")
	if len(list) != 1 {
		t.Fatalf("%d sessions", len(list))
	}
	u, _ := st.UserByName(t.Context(), "keny")
	if a.cookie == "" || strings.Contains(a.cookie, list[0].Hash) || strings.Contains(list[0].Stamp, u.PasswordHash) {
		t.Error("the database holds what opens a session")
	}
	b.post("/compte", "/deconnexion", url.Values{})
	if open(a) {
		t.Error("signed out on one, still open on the other")
	}
}

func TestSessionsEnd(t *testing.T) {
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	ss := sessions{store: memory.New()}
	u := store.User{Name: "keny", PasswordHash: "x"}
	open := func(id string, at time.Time) bool {
		s, err := ss.get(t.Context(), id, at)
		if err != nil {
			t.Fatal(err)
		}
		return s != nil
	}
	s, err := ss.create(t.Context(), u, proof{}, now)
	if err != nil {
		t.Fatal(err)
	}
	at := now
	for at.Sub(now) < sessionMax-time.Hour {
		if at = at.Add(time.Hour); !open(s.id, at) {
			t.Fatalf("closed after %s of visits", at.Sub(now))
		}
	}
	if open(s.id, now.Add(sessionMax+time.Second)) {
		t.Error("open past its longest life")
	}
	s, _ = ss.create(t.Context(), u, proof{}, now)
	if open(s.id, now.Add(sessionIdle+time.Second)) {
		t.Error("open after a long silence")
	}
	if open("", now) || open("unknown", now) {
		t.Error("open without a session")
	}
	kept, _ := ss.create(t.Context(), u, proof{"https://id.example", "1", "a"}, now)
	gone, _ := ss.create(t.Context(), u, proof{"https://id.example", "1", "b"}, now)
	if err := ss.endFrom(t.Context(), "https://id.example", func(p proof) bool { return p.session == "b" }); err != nil {
		t.Fatal(err)
	}
	if !open(kept.id, now) || open(gone.id, now) {
		t.Error("the provider signed out the wrong session")
	}
}

type brokenSessions struct{ store.ConsoleSessionStore }

func (brokenSessions) ConsoleSession(context.Context, string) (store.ConsoleSession, error) {
	return store.ConsoleSession{}, errors.New("down")
}

func TestSessionDuringAnOutage(t *testing.T) {
	s, st, _, h := liveServer(t)
	b := loginAs(t, st, h, "keny")
	real := s.sessions.store
	s.sessions.store = brokenSessions{real}
	if res, _ := b.get("/compte"); res.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("outage: %d", res.StatusCode)
	}
	s.sessions.store = real
	if res, _ := b.get("/compte"); res.StatusCode != http.StatusOK {
		t.Errorf("signed out by an outage: %d", res.StatusCode)
	}
}

func TestActivez(t *testing.T) {
	s, _, _, _ := liveServer(t)
	active := false
	s.Active = func() bool { return active }
	b := &browser{t: t, h: handler(t, s)}
	if res, _ := b.get("/activez"); res.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("standby: %d", res.StatusCode)
	}
	active = true
	if res, _ := b.get("/activez"); res.StatusCode != http.StatusOK {
		t.Errorf("active: %d", res.StatusCode)
	}
}
