package portal

import (
	"context"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/tenant"
)

func TestTickets(t *testing.T) {
	b := newBench(t)
	srv := b.withMail()
	ctx := context.Background()
	hers := ref("clientxcms", "1").String()
	alice := b.as("alice")
	if code, body, _ := alice.get("/tickets"); code != 404 {
		t.Errorf("off: %d", code)
	} else {
		lacks(t, "off", body, `href="/tickets"`)
	}
	set, err := b.st.PortalSettings(ctx)
	b.must(err)
	set.Tickets = []tenant.Panel{{Source: "clientxcms:main", URL: "https://www.example.com/client/support"}, {Source: "whmcs:old", URL: "https://old.example.com"}}
	b.must(b.st.SavePortalSettings(ctx, set))
	b.must(b.st.SetClientMail(ctx, "alice", tenant.MailKinds, "fr", nil))
	b.must(b.srv.MailNews(ctx))
	received(t, srv)

	_, body, _ := alice.get("/tickets")
	contains(t, "not read yet", body, "pas lisibles", "Écrire au support")
	lacks(t, "not read yet", body, "Aucun ticket", "old.example.com")
	b.must(b.st.SaveClientTickets(ctx, tenant.Tickets{Customer: hers, Source: "clientxcms:main", At: b.now(), ExpiresAt: b.now().Add(tenant.TicketsTTL), List: []tenant.Ticket{
		{ID: "41", Subject: "Mon <b>souci</b>", Status: core.TicketAnswered, Service: serviceID("100"), URL: "https://www.example.com/client/support/41", OpenedAt: b.now(), UpdatedAt: b.now()},
		{ID: "40", Subject: "Facture", Status: core.TicketClosed, URL: "https://www.example.com/client/support/40", UpdatedAt: b.now()}}}))
	_, body, _ = alice.get("/tickets")
	contains(t, "list", body, "Mon &lt;b&gt;souci", "Nous avons répondu", "Fermé", "mc-alice", `href="https://www.example.com/client/support/41"`)
	_, body, _ = alice.get("/notifications")
	contains(t, "answered", body, "Mon &lt;b&gt;souci", "nous vous avons répondu")
	lacks(t, "answered", body, "Facture")
	b.must(b.srv.MailNews(ctx))
	none(t, "the other system writes already", srv)

	// Private words: for the owner alone.
	b.must(b.st.CreateClient(ctx, tenant.Account{ID: "carl", Email: "carl@example.net", Name: "carl", PasswordHash: passwordHash(t), CreatedAt: b.now()}))
	b.must(b.st.CreateClientAccess(ctx, tenant.Access{ID: "access-carl", Account: "carl", Customer: hers, Parent: "access-alice",
		Rights: tenant.Rights{AllServices: true, Sections: tenant.Sections}, CreatedAt: b.now()}))
	for _, who := range []string{"bob", "carl"} {
		v := b.as(who)
		for _, path := range []string{"/tickets", "/notifications", "/"} {
			_, body, _ := v.get(path)
			lacks(t, who+" "+path, body, "souci", "Facture")
		}
	}
	raw, _ := b.token(alice, tenant.Sections...)
	_, body = b.api(raw, "/notifications")
	lacks(t, "api", body, "souci")

	b.later(tenant.TicketsTTL)
	_, body, _ = b.as("alice").get("/tickets")
	contains(t, "too old", body, "pas lisibles")
	lacks(t, "too old", body, "souci")
}
