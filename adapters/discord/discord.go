// Package discord reads the support tickets of a Discord server. It does
// not depend on the bot that opens them: a ticket is a private channel in
// one of the chosen categories, or a thread of one of the chosen channels.
//
// It signs in with a bot of its own, which needs "View Channels" and "Read
// Message History" there ("Manage Threads" to see private threads) and the
// Message Content intent. It only issues GET requests.
package discord

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

const (
	maxTickets  = 300
	maxMessages = 100 // API maximum
	userTTL     = 6 * time.Hour
)

// Warnings of Collect, shown in the console.
const (
	NoContent = "Discord ne donne pas le texte des messages à ce bot : active « Message Content Intent » dans son application Discord, page Bot"
	NotFound  = "catégorie ou salon introuvable sur ce serveur : %s"
)

type Adapter struct {
	name, baseURL, guild string
	parents              []string // categories and channels that hold tickets
	http                 *httpx.Client
	now                  func() time.Time

	mu    sync.Mutex
	users map[string]cachedUser
}

type cachedUser struct {
	user
	at time.Time
}

func New(name, baseURL, token, guild string, parents []string) *Adapter {
	return &Adapter{name: name, baseURL: strings.TrimRight(baseURL, "/"), guild: guild, parents: parents, now: time.Now, users: map[string]cachedUser{},
		http: httpx.New(map[string]string{
			"Authorization": "Bot " + token,
			"Accept":        "application/json",
			"User-Agent":    "DiscordBot (https://github.com/kenyrb974/cairn, 1)", // the form Discord asks for
		})}
}

func (a *Adapter) Name() string    { return a.name }
func (a *Adapter) System() string  { return "discord" }
func (a *Adapter) Kind() core.Kind { return core.KindSupport }

// --- wire types --------------------------------------------------------------

type channel struct {
	ID         string  `json:"id"`
	Type       int     `json:"type"`
	Name       string  `json:"name"`
	ParentID   *string `json:"parent_id"`
	LastID     *string `json:"last_message_id"`
	Overwrites []struct {
		ID   string `json:"id"`
		Type int    `json:"type"` // 1: a member
	} `json:"permission_overwrites"`
}

const channelText = 0

type user struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Display  string `json:"global_name"`
	Bot      bool   `json:"bot"`
}

func (u user) name() string {
	if u.Display != "" {
		return u.Display
	}
	return u.Username
}

type message struct {
	Type        int    `json:"type"`
	Content     string `json:"content"`
	Author      user   `json:"author"`
	Timestamp   string `json:"timestamp"`
	Mentions    []user `json:"mentions"`
	Attachments []struct {
		Filename string `json:"filename"`
	} `json:"attachments"`
	Embeds []struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		Fields      []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"fields"`
	} `json:"embeds"`
	Components []component `json:"components"`
	Stickers   []struct {
		Name string `json:"name"`
	} `json:"sticker_items"`
	Poll *struct {
		Question struct {
			Text string `json:"text"`
		} `json:"question"`
	} `json:"poll"`
	// Forwarded: what another message said.
	Snapshots []struct {
		Message message `json:"message"`
	} `json:"message_snapshots"`
}

// component: since 2025 a bot may write its whole message in these, with no
// content and no embed. The text is in those of type 10, inside others.
type component struct {
	Type       int         `json:"type"`
	Content    string      `json:"content"`
	Components []component `json:"components"`
}

func texts(list []component) (out []string) {
	for _, c := range list {
		if c.Type == 10 {
			out = append(out, c.Content)
		}
		out = append(out, texts(c.Components)...)
	}
	return out
}

// --- reading -----------------------------------------------------------------

func (a *Adapter) get(ctx context.Context, path string, out any) error {
	return a.http.GetJSON(ctx, a.baseURL+path, out)
}

// Collect checks the access and counts the tickets. Their content stays
// out of the inventory.
func (a *Adapter) Collect(ctx context.Context) (*core.Partial, error) {
	list, channels, err := a.read(ctx)
	if err != nil {
		return nil, err
	}
	p := &core.Partial{Tickets: len(list.Tickets)}
	for _, id := range a.parents {
		if !slices.ContainsFunc(channels, func(c channel) bool { return c.ID == id }) {
			p.Warnings = append(p.Warnings, fmt.Sprintf(NotFound, id))
		}
	}
	var app struct {
		Flags int `json:"flags"`
	}
	const contentFlags = 1<<18 | 1<<19 // GATEWAY_MESSAGE_CONTENT, and _LIMITED
	if err := a.get(ctx, "/applications/@me", &app); err == nil && app.Flags&contentFlags == 0 {
		p.Warnings = append(p.Warnings, NoContent)
	}
	return p, nil
}

func (a *Adapter) Tickets(ctx context.Context) (core.TicketList, error) {
	list, _, err := a.read(ctx)
	return list, err
}

func (a *Adapter) read(ctx context.Context) (core.TicketList, []channel, error) {
	var out core.TicketList
	var channels []channel
	if err := a.get(ctx, "/guilds/"+url.PathEscape(a.guild)+"/channels", &channels); err != nil {
		return out, nil, fmt.Errorf("channels: %w", err)
	}
	var active struct {
		Threads []channel `json:"threads"`
	}
	if err := a.get(ctx, "/guilds/"+url.PathEscape(a.guild)+"/threads/active", &active); err != nil {
		return out, nil, fmt.Errorf("threads: %w", err)
	}
	in := func(c channel) bool { return c.ParentID != nil && slices.Contains(a.parents, *c.ParentID) }
	names := map[string]string{}
	var found []channel
	for _, c := range channels {
		names[c.ID] = c.Name
		if c.Type == channelText && in(c) {
			found = append(found, c)
		}
	}
	threads := map[string]bool{}
	for _, c := range active.Threads {
		if in(c) {
			threads[c.ID] = true
			found = append(found, c)
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].updated().After(found[j].updated()) })
	for _, c := range found {
		people, err := a.people(ctx, c)
		if err != nil {
			return core.TicketList{}, nil, err
		}
		// A channel nobody was let into by name is not a ticket: the panel
		// where they are opened, the rules, the logs...
		if len(people) == 0 && !threads[c.ID] {
			continue
		}
		if len(out.Tickets) == maxTickets {
			out.Cut = true
			break
		}
		t := core.Ticket{Ref: core.SourceRef{System: "discord", Instance: a.name, ID: c.ID}, Subject: c.Name, Status: core.TicketOpen,
			Department: names[*c.ParentID], OpenedAt: snowflakeTime(c.ID), UpdatedAt: c.updated(),
			URL: "https://discord.com/channels/" + a.guild + "/" + c.ID}
		if len(people) == 1 { // two people: nothing says which one asks
			t.Contact = core.TicketContact{ID: people[0].ID, Name: people[0].name()}
		}
		out.Tickets = append(out.Tickets, t)
	}
	return out, channels, nil
}

func (c channel) updated() time.Time {
	if c.LastID != nil {
		return snowflakeTime(*c.LastID)
	}
	return snowflakeTime(c.ID)
}

// people are the members let into the channel by name, bots apart.
func (a *Adapter) people(ctx context.Context, c channel) ([]user, error) {
	var out []user
	for _, o := range c.Overwrites {
		if o.Type != 1 {
			continue
		}
		u, err := a.user(ctx, o.ID)
		if err != nil {
			return nil, fmt.Errorf("user: %w", err)
		}
		if !u.Bot {
			out = append(out, u)
		}
	}
	return out, nil
}

func (a *Adapter) user(ctx context.Context, id string) (user, error) {
	a.mu.Lock()
	c, ok := a.users[id]
	a.mu.Unlock()
	if ok && a.now().Sub(c.at) < userTTL {
		return c.user, nil
	}
	var u user
	err := a.get(ctx, "/users/"+url.PathEscape(id), &u)
	var se *httpx.StatusError
	if errors.As(err, &se) && se.Code == http.StatusNotFound {
		u, err = user{ID: id, Username: id}, nil // account deleted
	}
	if err != nil {
		return user{}, err
	}
	a.mu.Lock()
	a.users[id] = cachedUser{u, a.now()}
	a.mu.Unlock()
	return u, nil
}

// Conversation reads the last messages of a ticket.
func (a *Adapter) Conversation(ctx context.Context, t core.Ticket) (core.Conversation, error) {
	var out core.Conversation
	var list []message
	if err := a.get(ctx, "/channels/"+url.PathEscape(t.Ref.ID)+"/messages?limit="+strconv.Itoa(maxMessages), &list); err != nil {
		var se *httpx.StatusError
		if errors.As(err, &se) && se.Code == http.StatusForbidden {
			err = fmt.Errorf("%w: %w", core.ErrTicketRights, err)
		}
		return out, err
	}
	out.Cut = len(list) == maxMessages
	slices.Reverse(list) // newest first
	for _, m := range list {
		if m.Type != 0 && m.Type != 19 && m.Type != 20 && m.Type != 23 {
			continue // somebody joined, a message was pinned...
		}
		at, err := time.Parse(time.RFC3339, m.Timestamp)
		if err != nil {
			return core.Conversation{}, fmt.Errorf("message time: %w", err)
		}
		msg := core.TicketMessage{Author: m.Author.name(), At: at, Text: m.text()}
		switch {
		case m.Author.Bot:
			msg.Side = core.SideBot
		case t.Contact.ID != "" && m.Author.ID == t.Contact.ID:
			msg.Side = core.SideCustomer
		}
		for _, f := range m.Attachments {
			msg.Files = append(msg.Files, f.Filename)
		}
		for _, s := range m.Snapshots {
			for _, f := range s.Message.Attachments {
				msg.Files = append(msg.Files, f.Filename)
			}
		}
		msg.Hidden = msg.Text == "" && len(msg.Files) == 0 && len(m.Components) == 0 && m.Poll == nil
		out.Messages = append(out.Messages, msg)
	}
	return out, nil
}

// text joins what a reader sees: the content, then the frames of a bot,
// which often hold the answers to the ticket's form.
func (m message) text() string {
	parts := []string{m.Content}
	for _, e := range m.Embeds {
		parts = append(parts, e.Title, e.Description)
		for _, f := range e.Fields {
			parts = append(parts, strings.TrimSpace(f.Name+"\n"+f.Value))
		}
	}
	parts = append(parts, texts(m.Components)...)
	if m.Poll != nil {
		parts = append(parts, m.Poll.Question.Text)
	}
	for _, s := range m.Snapshots {
		parts = append(parts, s.Message.text())
	}
	for _, s := range m.Stickers {
		parts = append(parts, "["+s.Name+"]")
	}
	parts = slices.DeleteFunc(parts, func(s string) bool { return strings.TrimSpace(s) == "" })
	text := strings.Join(parts, "\n")
	for _, u := range m.Mentions {
		text = strings.NewReplacer("<@"+u.ID+">", "@"+u.name(), "<@!"+u.ID+">", "@"+u.name()).Replace(text)
	}
	return text
}

// snowflakeTime reads the creation time held in a Discord identifier.
func snowflakeTime(id string) time.Time {
	n, err := strconv.ParseUint(id, 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.UnixMilli(int64(n>>22) + 1420070400000).UTC()
}
