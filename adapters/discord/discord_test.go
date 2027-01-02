package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

const guild = "100000000000000001"

type fakeDiscord struct {
	flags     int
	forbidden string // path that answers 403
	users     int    // requests
}

func (f *fakeDiscord) adapter(t *testing.T, parents ...string) *Adapter {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write: %s %s", r.Method, r.URL)
		}
		if r.Header.Get("Authorization") != "Bot test-token" || !strings.HasPrefix(r.Header.Get("User-Agent"), "DiscordBot (") {
			t.Errorf("headers = %v", r.Header)
		}
		file := func(name string) { http.ServeFile(w, r, filepath.Join("..", "..", "testdata", "discord", "v10", name)) }
		switch p := r.URL.Path; {
		case p == f.forbidden:
			http.Error(w, `{"message":"Missing Access","code":50001}`, http.StatusForbidden)
		case p == "/guilds/"+guild+"/channels":
			file("channels.json")
		case p == "/guilds/"+guild+"/threads/active":
			file("threads.json")
		case p == "/channels/1300000000000000000/messages":
			file("messages.json")
		case p == "/applications/@me":
			fmt.Fprintf(w, `{"id":"1","flags":%d}`, f.flags)
		case p == "/users/300000000000000002":
			http.NotFound(w, r) // deleted account
		case strings.HasPrefix(p, "/users/"):
			f.users++
			id := strings.TrimPrefix(p, "/users/")
			fmt.Fprintf(w, `{"id":%q,"username":"bobby","global_name":"Bobby","bot":%t}`, id, strings.HasSuffix(id, "9"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return New("discord", srv.URL, "test-token", guild, parents)
}

func TestTickets(t *testing.T) {
	f := &fakeDiscord{}
	a := f.adapter(t, "110000000000000001", "120000000000000005")
	list, err := a.Tickets(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	byName := map[string]core.Ticket{}
	for _, x := range list.Tickets {
		names = append(names, x.Subject)
		byName[x.Subject] = x
	}
	// Neither the panel where tickets are opened, nor private channels
	// outside the chosen categories.
	if got := strings.Join(names, " "); got != "ticket-0007 ticket-0008 fil-zoe" {
		t.Fatalf("tickets = %s", got)
	}
	x := byName["ticket-0007"]
	if x.Contact != (core.TicketContact{ID: "300000000000000001", Name: "Bobby"}) || x.Department != "Tickets" || x.Status != core.TicketOpen ||
		x.URL != "https://discord.com/channels/"+guild+"/1300000000000000000" || x.CustomerRef != "" {
		t.Errorf("ticket = %+v", x)
	}
	if want := time.UnixMilli(1300000000000000000>>22 + 1420070400000).UTC(); !x.OpenedAt.Equal(want) || !x.UpdatedAt.After(want) {
		t.Errorf("times = %v %v", x.OpenedAt, x.UpdatedAt)
	}
	for _, n := range []string{"ticket-0008", "fil-zoe"} { // two people, and a thread
		if byName[n].Contact.ID != "" {
			t.Errorf("%s: contact guessed: %+v", n, byName[n].Contact)
		}
	}
	before := f.users
	if _, err := a.Tickets(context.Background()); err != nil || f.users != before {
		t.Errorf("accounts read again: %d, %v", f.users-before, err)
	}
}

func TestConversation(t *testing.T) {
	a := (&fakeDiscord{}).adapter(t, "110000000000000001")
	c, err := a.Conversation(context.Background(), core.Ticket{Ref: core.SourceRef{ID: "1300000000000000000"}, Contact: core.TicketContact{ID: "300000000000000001"}})
	if err != nil {
		t.Fatal(err)
	}
	m := c.Messages
	if len(m) != 4 {
		t.Fatalf("messages = %+v", m)
	}
	if m[0].Side != core.SideBot || m[0].Text != "Nouveau ticket\nPseudo\nbobby_mc" {
		t.Errorf("bot = %+v", m[0])
	}
	if m[1].Side != core.SideCustomer || m[1].Files[0] != "capture.png" || m[1].Hidden {
		t.Errorf("customer = %+v", m[1])
	}
	if m[2].Side != core.SideUnknown || m[2].Text != "Oui @Bobby, je regarde." {
		t.Errorf("team = %+v", m[2])
	}
	if !m[3].Hidden {
		t.Error("a message without its text is not reported")
	}
}

func TestCollect(t *testing.T) {
	f := &fakeDiscord{}
	a := f.adapter(t, "110000000000000001", "999999999999999999")
	p, err := a.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if p.Tickets != 2 || len(p.Warnings) != 2 || !strings.Contains(p.Warnings[0], "999999999999999999") || p.Warnings[1] != NoContent {
		t.Errorf("partial = %+v", p)
	}
	f.flags = 1 << 19
	if p, _ = a.Collect(context.Background()); len(p.Warnings) != 1 {
		t.Errorf("warnings = %v", p.Warnings)
	}
}

// The message of a bot made of components only, a poll and a forwarded
// message, in the form of Discord's own description of its API.
func TestTextOfNewMessages(t *testing.T) {
	var list []message
	if err := json.Unmarshal([]byte(`[
		{"content":"","embeds":[],"flags":32768,"components":[{"type":17,"id":1,"accent_color":null,"components":[
			{"type":9,"id":2,"components":[{"type":10,"id":3,"content":"**Ticket de Bobby**"}],"accessory":{"type":11,"media":{"url":"https://example.net/a.png"}}},
			{"type":14,"id":4,"divider":true},{"type":10,"id":5,"content":"Serveur : survie"},
			{"type":1,"id":6,"components":[{"type":2,"id":7,"style":4,"label":"Fermer"}]}]}]},
		{"content":"","poll":{"question":{"text":"On redémarre ?"},"answers":[],"allow_multiselect":false}},
		{"content":"","message_snapshots":[{"message":{"type":0,"content":"Il ne démarre plus","attachments":[{"filename":"log.txt"}]}}]}
	]`), &list); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"**Ticket de Bobby**\nServeur : survie", "On redémarre ?", "Il ne démarre plus"} {
		if got := list[i].text(); got != want {
			t.Errorf("message %d: %q", i, got)
		}
	}
}

func TestNoAccessToChannel(t *testing.T) {
	a := (&fakeDiscord{forbidden: "/channels/1300000000000000000/messages"}).adapter(t, "110000000000000001")
	if _, err := a.Conversation(context.Background(), core.Ticket{Ref: core.SourceRef{ID: "1300000000000000000"}}); !errors.Is(err, core.ErrTicketRights) {
		t.Errorf("err = %v", err)
	}
}
