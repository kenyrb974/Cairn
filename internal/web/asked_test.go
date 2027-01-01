package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/transfer"
)

type askedChannel struct{ got []alert.Event }

func (*askedChannel) Name() string            { return "team" }
func (*askedChannel) Wants(k alert.Kind) bool { return k == alert.KindRequest }
func (c *askedChannel) Send(_ context.Context, e alert.Event) error {
	c.got = append(c.got, e)
	return nil
}

// The team is told once of what customers wait for, without their name.
func TestTeamIsToldOfRequests(t *testing.T) {
	s, st, _, _, _, _ := moveServer(t)
	s.AccountBox, s.PortalBox = &secret.Box{Env: strings.Repeat("k", 40)}, &secret.Box{Env: strings.Repeat("p", 40)}
	s.Outside = func(transfer.Outside) (core.Source, string, error) { return nil, "", nil }
	asking(t, s, st)
	team := &askedChannel{}
	s.Alerts = &alert.Monitor{Notifiers: []alert.Notifier{team}, Now: s.Now}
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s.alertRequests(ctx)
	if len(team.got) != 0 {
		t.Fatalf("nothing asked: %+v", team.got)
	}
	must(tenant.SendRequest(ctx, st, tenant.Request{ID: "one", Customer: "clientxcms:main:1", Name: "mc", From: "x"}, s.Now()))
	must(st.CreateHandover(ctx, tenant.Handover{ID: "h", Name: "vps", From: "clientxcms:main:1", FromName: "Secret", State: tenant.HandoverConfirmed}))
	must(st.CreateHandover(ctx, tenant.Handover{ID: "early", Name: "not-yet", State: tenant.HandoverOffered, CreatedAt: s.Now()}))
	must(st.AddProposal(ctx, store.Proposal{ID: "p", Extension: "org.a.x", Customer: "clientxcms:main:1", Action: store.ProposeRestart, Target: "pterodactyl:eu:11", Service: "jeu", State: store.ProposalOpen, CreatedAt: s.Now(), ExpiresAt: s.Now().Add(time.Hour)}))
	s.alertRequests(ctx)
	s.alertRequests(ctx)
	if len(team.got) != 1 || len(team.got[0].Lines) != 3 {
		t.Fatalf("%+v", team.got)
	}
	text := team.got[0].Text()
	for _, want := range []string{"3 demandes de clients", "mc : copier", "vps : changer de titulaire", "jeu : Redémarrer"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in %s", want, text)
		}
	}
	if strings.Contains(text, "Secret") || strings.Contains(text, "clientxcms:main:1") || strings.Contains(text, "not-yet") {
		t.Errorf("too much: %s", text)
	}
	// Answered: nothing more is said, and a later one is told again.
	q, err := st.ClientRequest(ctx, "one")
	must(err)
	_, err = st.CloseClientRequest(ctx, q.Close(tenant.RequestRefused, "ops", "non", s.Now()), q.State)
	must(err)
	s.alertRequests(ctx)
	if len(team.got) != 1 {
		t.Errorf("told of an answer: %+v", team.got[1:])
	}
	must(tenant.SendRequest(ctx, st, tenant.Request{ID: "two", Customer: "clientxcms:main:1", Name: "mc", Backup: "b", From: "x"}, s.Now()))
	s.alertRequests(ctx)
	if len(team.got) != 2 || !strings.Contains(team.got[1].Text(), "mc : remettre une sauvegarde") {
		t.Errorf("%+v", team.got)
	}
}
