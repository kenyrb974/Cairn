package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/store"
)

// fakeTickets is a source of tickets that can fail.
type fakeTickets struct {
	name, system string
	list         core.TicketList
	talk         map[string][]core.TicketMessage
	err          error
	reads        int
}

func (f *fakeTickets) Name() string   { return f.name }
func (f *fakeTickets) System() string { return f.system }
func (f *fakeTickets) Tickets(context.Context) (core.TicketList, error) {
	f.reads++
	return f.list, f.err
}
func (f *fakeTickets) Conversation(_ context.Context, t core.Ticket) (core.Conversation, error) {
	return core.Conversation{Messages: f.talk[t.Ref.ID]}, f.err
}

// ticketOperator adds tickets to the fake systems.
type ticketOperator struct {
	Operator
	readers []core.TicketReader
}

func (o ticketOperator) TicketReaders() []core.TicketReader { return o.readers }

func demoTickets(now time.Time) (*fakeTickets, *fakeTickets) {
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	cx, dc := "clientxcms", "discord"
	const discordURL = "https://discord.com/channels/100000000000000001/"
	xcms := &fakeTickets{name: "main", system: cx, list: core.TicketList{Tickets: []core.Ticket{
		{Ref: ref(cx, "main", "41"), Subject: "Mon serveur ne démarre plus", Status: core.TicketWaiting, Priority: "high", Department: "Technique",
			CustomerRef: "clientxcms:main:1", ServiceRef: "clientxcms:main:101", OpenedAt: ago(26 * time.Hour), UpdatedAt: ago(3 * time.Hour), URL: "https://clients.example.net/admin/helpdesk/tickets/41"},
		{Ref: ref(cx, "main", "40"), Subject: "Changer de moyen de paiement", Status: core.TicketAnswered, Priority: "low", Department: "Facturation",
			CustomerRef: "clientxcms:main:3", OpenedAt: ago(50 * time.Hour), UpdatedAt: ago(20 * time.Hour), URL: "https://clients.example.net/admin/helpdesk/tickets/40"},
		{Ref: ref(cx, "main", "38"), Subject: "Ajouter un sous-domaine", Status: core.TicketClosed, Priority: "medium", Department: "Technique",
			CustomerRef: "clientxcms:main:2", ServiceRef: "clientxcms:main:101", OpenedAt: ago(200 * time.Hour), UpdatedAt: ago(150 * time.Hour), URL: "https://clients.example.net/admin/helpdesk/tickets/38"},
	}}, talk: map[string][]core.TicketMessage{"41": {
		{Author: "Alice Martin", Side: core.SideCustomer, At: ago(26 * time.Hour), Text: "Bonjour,\nmon serveur reste bloqué au démarrage depuis la mise à jour.\n<script>alert(1)</script>", Files: []string{"latest.log"}},
		{Author: "sam", Side: core.SideStaff, At: ago(25 * time.Hour), Text: "Bonjour Alice, quelle version as-tu installée ?"},
		{Author: "Alice Martin", Side: core.SideCustomer, At: ago(3 * time.Hour), Text: "La 1.21.4, avec trois nouveaux plugins."},
	}}}
	discord := &fakeTickets{name: "discord", system: dc, list: core.TicketList{Tickets: []core.Ticket{
		{Ref: ref(dc, "discord", "200000000000000001"), Subject: "ticket-0007", Status: core.TicketOpen, Department: "Support", Contact: core.TicketContact{ID: "300000000000000001", Name: "bobby"},
			OpenedAt: ago(5 * time.Hour), UpdatedAt: ago(time.Hour), URL: discordURL + "200000000000000001"},
		{Ref: ref(dc, "discord", "200000000000000002"), Subject: "ticket-0008", Status: core.TicketOpen, Department: "Support",
			OpenedAt: ago(4 * time.Hour), UpdatedAt: ago(2 * time.Hour), URL: discordURL + "200000000000000002"},
	}}, talk: map[string][]core.TicketMessage{"200000000000000001": {
		{Author: "Bot tickets", Side: core.SideBot, At: ago(5 * time.Hour), Text: "Ton pseudo en jeu\nbobby"},
		{Author: "bobby", Side: core.SideCustomer, At: ago(4 * time.Hour), Text: "Salut, je peux passer mon serveur à 8 Go ?"},
		{Author: "Sam", At: ago(time.Hour), Text: "Oui, je regarde la place qu'il reste."},
	}, "200000000000000002": {{Author: "zoe", At: ago(2 * time.Hour), Hidden: true}}}}
	return xcms, discord
}

func ticketServer(t *testing.T) (*Server, *fakeTickets, *fakeTickets, *browser) {
	s, st, f, _ := liveServer(t)
	withConsoleSettings(t, s, st)
	x, d := demoTickets(demoNow)
	s.Operator = ticketOperator{fakeOperator{f}, []core.TicketReader{x, d}}
	b := &browser{t: t, h: handler(t, s)}
	b.login("keny", testPassword)
	return s, x, d, b
}

func ticketURL(ref string) string { return ticketsPath + "/" + url.PathEscape(ref) }

func hasTexts(t *testing.T, where, body string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("%s: %q missing", where, w)
		}
	}
}

func TestTicketList(t *testing.T) {
	_, x, _, b := ticketServer(t)
	_, body := b.get(ticketsPath)
	hasTexts(t, "list", body, "Mon serveur ne démarre plus", "Alice Martin", "survie-alice", "ticket-0007", "bobby", "Non relié")
	if strings.Contains(body, "Ajouter un sous-domaine") {
		t.Error("a closed ticket is in the open ones")
	}
	if strings.Index(body, "Mon serveur ne") > strings.Index(body, "ticket-0007") {
		t.Error("the ticket to answer is not first")
	}
	_, body = b.get(ticketsPath + "?etat=closed")
	hasTexts(t, "closed", body, "Ajouter un sous-domaine", "Bob Leroy")
	// The source ties it to a service of somebody else: not shown.
	if strings.Contains(body, "survie-alice") {
		t.Error("a ticket shows the service of another customer")
	}
	_, body = b.get(ticketsPath + "?client=sans&q=BOBBY")
	hasTexts(t, "filter", body, "ticket-0007")
	if strings.Contains(body, "ticket-0008") || strings.Contains(body, "Mon serveur ne") {
		t.Error("filters")
	}
	if x.reads != 1 {
		t.Errorf("%d readings within a minute, want 1", x.reads)
	}
	_, body = b.get("/")
	hasTexts(t, "dashboard", body, "Tickets à répondre", "4 ouverts")
	_, body = b.get("/facturation/clients/" + url.PathEscape("clientxcms:main:1"))
	hasTexts(t, "customer", body, "Mon serveur ne démarre plus")
}

func TestTicketPage(t *testing.T) {
	_, _, _, b := ticketServer(t)
	_, body := b.get(ticketURL("clientxcms:main:41"))
	hasTexts(t, "ticket", body, "quelle version", "&lt;script&gt;alert(1)", "latest.log", "Services de ce client", `rel="noopener noreferrer"`, "https://clients.example.net/admin/helpdesk/tickets/41")
	if strings.Contains(body, "Relier à un client") {
		t.Error("ClientXCMS knows the customer: nothing to tie")
	}
	_, body = b.get(ticketURL("discord:discord:200000000000000002"))
	hasTexts(t, "hidden text", body, "Message Content Intent", "Texte non transmis", "seul ce ticket")
	// Another channel of the Discord server is not a ticket.
	if res, _ := b.get(ticketURL("discord:discord:999999999999999999")); res.StatusCode != http.StatusNotFound {
		t.Errorf("unlisted channel: %d", res.StatusCode)
	}
}

func TestTicketLink(t *testing.T) {
	s, _, d, b := ticketServer(t)
	path := ticketURL("discord:discord:200000000000000001")
	if res, _ := b.post(path, path+"/client", url.Values{"customer": {"clientxcms:main:999"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("unknown customer: %d", res.StatusCode)
	}
	if res, _ := b.post(path, path+"/client", url.Values{}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("no customer: %d", res.StatusCode)
	}
	// The next ticket of the same account follows.
	next := d.list.Tickets[0]
	next.Ref.ID, next.Subject = "200000000000000009", "ticket-0009"
	d.list.Tickets = append(d.list.Tickets, next)
	s.ticketCache = ticketCache{}
	if res, _ := b.post(path, path+"/client", url.Values{"customer": {"clientxcms:main:2"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("link: %d", res.StatusCode)
	}
	_, body := b.get("/facturation/clients/" + url.PathEscape("clientxcms:main:2"))
	hasTexts(t, "customer", body, "ticket-0007", "ticket-0009")
	if strings.Contains(body, "ticket-0008") {
		t.Error("a ticket of an unknown contact was tied")
	}
	ev, _ := s.Store.ListAudit(t.Context(), store.AuditFilter{Target: "ticket:discord:discord:user/300000000000000001"})
	if len(ev) != 2 || ev[0].Action != "ticket.link" || ev[0].Step != store.StepDone {
		t.Errorf("audit: %+v", ev)
	}
	b.post(path, path+"/client", url.Values{"retirer": {"1"}})
	if n := len(s.Settings.State().TicketLinks); n != 0 {
		t.Errorf("%d links left", n)
	}
	// What ClientXCMS says cannot be changed by hand.
	path = ticketURL("clientxcms:main:41")
	if res, _ := b.post(path, path+"/client", url.Values{"customer": {"clientxcms:main:2"}}); res.StatusCode != http.StatusNotFound {
		t.Errorf("tie a ClientXCMS ticket: %d", res.StatusCode)
	}
}

// Messages are for the people who help customers, whatever the address.
func TestTicketRoles(t *testing.T) {
	s, _, _, _ := ticketServer(t)
	s.loginLimiter = newLimiter(1000, 1000)
	st := s.Store.(interface {
		CreateUser(context.Context, store.User) error
	})
	h := handler(t, s)
	link := ticketURL("discord:discord:200000000000000001") + "/client"
	for role, ok := range map[string]bool{store.RoleCEO: true, store.RoleStaff: true, store.RoleAccountant: false, store.RoleTech: false,
		store.RoleBilling: false, store.RoleInfra: false, store.RoleNetwork: false} {
		u, err := store.NewUser("t-"+role, testPassword, []string{role}, "test", demoNow)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.CreateUser(t.Context(), u); err != nil {
			t.Fatal(err)
		}
		b := &browser{t: t, h: h}
		b.login("t-"+role, testPassword)
		want := http.StatusForbidden
		if ok {
			want = http.StatusOK
		}
		for _, p := range []string{ticketsPath, ticketURL("clientxcms:main:41")} {
			if res, _ := b.get(p); res.StatusCode != want {
				t.Errorf("%s %s: %d, want %d", role, p, res.StatusCode, want)
			}
		}
		if ok {
			continue
		}
		if res, _ := b.post("/compte", link, url.Values{"customer": {"clientxcms:main:2"}}); res.StatusCode != http.StatusForbidden {
			t.Errorf("%s ties a ticket: %d", role, res.StatusCode)
		}
		for _, p := range []string{"/", "/facturation/clients/" + url.PathEscape("clientxcms:main:1")} {
			if _, body := b.get(p); strings.Contains(body, "Mon serveur ne démarre plus") || strings.Contains(body, "Tickets à répondre") {
				t.Errorf("%s: %s shows tickets", role, p)
			}
		}
	}
	if len(s.Settings.State().TicketLinks) != 0 {
		t.Error("a refused form changed something")
	}
}

// A source that fails keeps its former list, and does not hide the others.
func TestTicketSourceDown(t *testing.T) {
	s, x, _, b := ticketServer(t)
	now := demoNow
	s.Now = func() time.Time { return now }
	b.get(ticketsPath)
	x.err = errors.Join(core.ErrTicketRights, &httpx.StatusError{Code: 403, Body: "private banner"})
	now = now.Add(2 * time.Minute)
	_, body := b.get(ticketsPath)
	hasTexts(t, "refused", body, "tickets:index", "Liste lue le", "Mon serveur ne démarre plus", "ticket-0007")
	if strings.Contains(body, "private banner") {
		t.Error("the page shows what the source answered")
	}
}

func TestTicketsWithoutSource(t *testing.T) {
	s, _, b := settingsBrowser(t)
	_ = s
	_, body := b.get(ticketsPath)
	hasTexts(t, "no source", body, "Aucune source de tickets", "Brancher un système")
}

func TestEnglishTickets(t *testing.T) {
	s, _, d, b := ticketServer(t)
	s.Lang = "en"
	d.err = core.ErrTicketRights
	for _, p := range []string{ticketsPath, ticketURL("clientxcms:main:41"), sourcesPath + "/nouveau?type=discord", "/facturation/clients/" + url.PathEscape("clientxcms:main:1")} {
		res, body := b.get(p)
		if res.StatusCode != 200 {
			t.Errorf("%s: %d", p, res.StatusCode)
		}
		for _, fr := range []string{"Équipe<", "À répondre", "Relié", "Le bot n'a pas", "Le bot n&#39;a pas", "Crée une application", "Rubrique", "Priorité"} {
			if strings.Contains(body, fr) {
				t.Errorf("%s: %q is not translated", p, fr)
			}
		}
	}
	for _, text := range []string{
		"La clé d'API ne permet pas de lire les tickets : ajoute-lui tickets:index et tickets:show, et vérifie que son propriétaire peut gérer les tickets dans ClientXCMS.",
		"Discord ne trouve pas ce serveur ou ce ticket : il a été fermé, ou le bot n'est pas sur le serveur.",
		"La lecture prend plus de temps que prévu : recharge la page dans un instant.",
		"Trop de tickets ouverts : seuls les plus récents sont affichés.",
		"Client relié. Ses prochains tickets depuis ce compte le seront aussi.", "Client relié à ce ticket.", "Lien avec le client retiré.",
	} {
		if catalogs["en"].text(text) == text {
			t.Errorf("no English for %q", text)
		}
	}
}
