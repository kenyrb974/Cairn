package tenant

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
)

// MemoryStore is the Store of tests and of the demo.
type MemoryStore struct {
	mu        sync.Mutex
	settings  Settings
	accounts  []Account
	accesses  []Access
	invites   []Invite
	tokens    []Token
	pages     []Page
	notices   []Notice
	usage     []Usage
	tickets   []Tickets
	entries   []Entry
	events    []Event
	requests  []Request
	handovers []Handover
	sessions  map[string]Session
}

func find[T any](list []T, match func(T) bool) (T, error) {
	if i := slices.IndexFunc(list, match); i >= 0 {
		return list[i], nil
	}
	var zero T
	return zero, store.ErrNotFound
}

func filter[T any](list []T, match func(T) bool) []T {
	var out []T
	for _, v := range list {
		if match(v) {
			out = append(out, v)
		}
	}
	return out
}

func change[T any](list []T, match func(T) bool, f func(*T)) error {
	i := slices.IndexFunc(list, match)
	if i < 0 {
		return store.ErrNotFound
	}
	f(&list[i])
	return nil
}

func (m *MemoryStore) PortalSettings(context.Context) (Settings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.settings
	s.Providers, s.Panels, s.Links, s.Themes = slices.Clone(s.Providers), slices.Clone(s.Panels), slices.Clone(s.Links), slices.Clone(s.Themes)
	return s, nil
}

func (m *MemoryStore) SavePortalSettings(_ context.Context, s Settings) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s.Providers, s.Panels, s.Links, s.Themes = slices.Clone(s.Providers), slices.Clone(s.Panels), slices.Clone(s.Links), slices.Clone(s.Themes)
	m.settings = s
	return nil
}

func (a Account) has(provider, subject string) bool {
	return slices.ContainsFunc(a.Identities, func(i Identity) bool { return i.Provider == provider && i.Subject == subject })
}

func (m *MemoryStore) taken(provider, subject string) bool {
	return slices.ContainsFunc(m.accounts, func(a Account) bool { return a.has(provider, subject) })
}

func (m *MemoryStore) CreateClient(_ context.Context, a Account) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if slices.ContainsFunc(m.accounts, func(x Account) bool { return x.Email == a.Email }) {
		return ErrEmailTaken
	}
	for _, i := range a.Identities {
		if m.taken(i.Provider, i.Subject) {
			return ErrIdentityTaken
		}
	}
	m.accounts = append(m.accounts, a)
	return nil
}

func (m *MemoryStore) ClientByID(_ context.Context, id string) (Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return find(m.accounts, func(a Account) bool { return a.ID == id })
}

func (m *MemoryStore) ClientByEmail(_ context.Context, email string) (Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return find(m.accounts, func(a Account) bool { return a.Email == email })
}

func (m *MemoryStore) ClientByIdentity(_ context.Context, provider, subject string) (Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return find(m.accounts, func(a Account) bool { return a.has(provider, subject) })
}

func (m *MemoryStore) changeAccount(id string, f func(*Account)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return change(m.accounts, func(a Account) bool { return a.ID == id }, f)
}

func (m *MemoryStore) SetClientPassword(_ context.Context, id, hash string) error {
	return m.changeAccount(id, func(a *Account) { a.PasswordHash = hash })
}

func (m *MemoryStore) SetClientTOTP(_ context.Context, id, secret string, since *time.Time, recovery []string) error {
	return m.changeAccount(id, func(a *Account) {
		a.TOTPSecret, a.TOTPSince, a.TOTPLastStep, a.RecoveryCodes = secret, since, 0, slices.Clone(recovery)
	})
}

func (m *MemoryStore) SetClientRecoveryCodes(_ context.Context, id string, recovery []string) error {
	return m.changeAccount(id, func(a *Account) { a.RecoveryCodes = slices.Clone(recovery) })
}

func (m *MemoryStore) UseClientTOTPStep(_ context.Context, id string, step int64) (ok bool, err error) {
	err = m.changeAccount(id, func(a *Account) {
		if ok = step > a.TOTPLastStep; ok {
			a.TOTPLastStep = step
		}
	})
	return ok, err
}

func (m *MemoryStore) UseClientRecoveryCode(_ context.Context, id, hash string) (ok bool, err error) {
	err = m.changeAccount(id, func(a *Account) {
		if ok = slices.Contains(a.RecoveryCodes, hash); ok {
			a.RecoveryCodes = slices.DeleteFunc(slices.Clone(a.RecoveryCodes), func(h string) bool { return h == hash })
		}
	})
	return ok, err
}

func (m *MemoryStore) AddClientIdentity(_ context.Context, id string, i Identity) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.taken(i.Provider, i.Subject) {
		return ErrIdentityTaken
	}
	return change(m.accounts, func(a Account) bool { return a.ID == id }, func(a *Account) {
		a.Identities = append(slices.Clone(a.Identities), i)
	})
}

func (m *MemoryStore) FollowClientIdentity(_ context.Context, id, name, email string, i Identity) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if slices.ContainsFunc(m.accounts, func(a Account) bool { return a.Email == email && a.ID != id }) {
		return ErrEmailTaken
	}
	return change(m.accounts, func(a Account) bool { return a.ID == id && a.has(i.Provider, i.Subject) }, func(a *Account) {
		a.Name, a.Email, a.Identities = name, email, slices.Clone(a.Identities)
		for n, x := range a.Identities {
			if x.Provider == i.Provider && x.Subject == i.Subject {
				a.Identities[n].Email = i.Email
			}
		}
	})
}

func (m *MemoryStore) CountLinked(_ context.Context, provider string) (linked, only int, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.accounts {
		if !slices.ContainsFunc(a.Identities, func(i Identity) bool { return i.Provider == provider }) {
			continue
		}
		linked++
		if a.PasswordHash == "" && len(a.Identities) == 1 {
			only++
		}
	}
	return linked, only, nil
}

func (m *MemoryStore) RemoveClientIdentity(_ context.Context, id, provider string) error {
	return m.changeAccount(id, func(a *Account) {
		a.Identities = filter(a.Identities, func(i Identity) bool { return i.Provider != provider })
	})
}

func (m *MemoryStore) SetClientReadKeys(_ context.Context, id string, keys []string) error {
	return m.changeAccount(id, func(a *Account) { a.ReadKeys = slices.Clone(keys) })
}

func (m *MemoryStore) SetClientMail(_ context.Context, id string, kinds []string, lang string, mailed []string) error {
	return m.changeAccount(id, func(a *Account) {
		a.MailKinds, a.MailLang, a.MailedKeys = slices.Clone(kinds), lang, slices.Clone(mailed)
	})
}

func (m *MemoryStore) SetClientMailed(_ context.Context, id string, mailed []string) error {
	return m.changeAccount(id, func(a *Account) { a.MailedKeys = slices.Clone(mailed) })
}

func (m *MemoryStore) AddClientLogin(_ context.Context, id string, l Login) error {
	return m.changeAccount(id, func(a *Account) {
		if l.Refused {
			a.RefusedLogins = recentLogins(a.RefusedLogins, l)
		} else {
			a.Logins = recentLogins(a.Logins, l)
		}
	})
}

func (m *MemoryStore) ForgetClientLogins(_ context.Context, before time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	keep := func(l Login) bool { return !l.At.Before(before) }
	for i := range m.accounts {
		m.accounts[i].Logins, m.accounts[i].RefusedLogins = filter(m.accounts[i].Logins, keep), filter(m.accounts[i].RefusedLogins, keep)
	}
	return nil
}

func (m *MemoryStore) SetClientAlerts(_ context.Context, id string, list []UsageAlert) error {
	return m.changeAccount(id, func(a *Account) { a.UsageAlerts = slices.Clone(list) })
}

func (m *MemoryStore) SetClientAlarms(_ context.Context, id string, list []UsageAlarm) error {
	return m.changeAccount(id, func(a *Account) { a.UsageAlarms = slices.Clone(list) })
}

func (m *MemoryStore) ClientsToAlert(context.Context) ([]Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return filter(m.accounts, func(a Account) bool { return len(a.UsageAlerts)+len(a.UsageAlarms) > 0 }), nil
}

func (m *MemoryStore) ClientsToMail(context.Context) ([]Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return filter(m.accounts, func(a Account) bool { return len(a.MailKinds) > 0 }), nil
}

func (m *MemoryStore) SaveClientDevice(_ context.Context, id string, d PushDevice) error {
	return m.changeAccount(id, func(a *Account) { a.Devices = AddDevice(a.Devices, d) })
}

func (m *MemoryStore) RemoveClientDevice(_ context.Context, id, device string) error {
	return m.changeAccount(id, func(a *Account) { a.Devices = filter(a.Devices, func(d PushDevice) bool { return d.ID != device }) })
}

func (m *MemoryStore) AddClientPasskey(_ context.Context, id string, p Passkey) error {
	return m.changeAccount(id, func(a *Account) {
		list := append(slices.Clone(a.Passkeys), p)
		a.Passkeys = list[max(0, len(list)-MaxPasskeys):]
	})
}

func (m *MemoryStore) UpdateClientPasskey(_ context.Context, id string, p Passkey) error {
	found := false
	err := m.changeAccount(id, func(a *Account) {
		a.Passkeys = slices.Clone(a.Passkeys)
		for i := range a.Passkeys {
			if a.Passkeys[i].ID == p.ID {
				a.Passkeys[i], found = p, true
			}
		}
	})
	if err == nil && !found {
		return store.ErrNotFound
	}
	return err
}

func (m *MemoryStore) RemoveClientPasskey(_ context.Context, id, passkey string) error {
	return m.changeAccount(id, func(a *Account) { a.Passkeys = filter(a.Passkeys, func(p Passkey) bool { return p.ID != passkey }) })
}

func (m *MemoryStore) SetClientPushOff(_ context.Context, id string, kinds []string) error {
	return m.changeAccount(id, func(a *Account) { a.PushOff = slices.Clone(kinds) })
}

func (m *MemoryStore) SetClientPushed(_ context.Context, id string, keys []string) error {
	return m.changeAccount(id, func(a *Account) { a.PushedKeys = slices.Clone(keys) })
}

func (m *MemoryStore) ClientsToPush(context.Context) ([]Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return filter(m.accounts, func(a Account) bool { return len(a.Devices) > 0 }), nil
}

func (m *MemoryStore) CreateClientAccess(_ context.Context, a Access) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.accesses = append(m.accesses, a)
	return nil
}

func (m *MemoryStore) ClientAccess(_ context.Context, id string) (Access, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return find(m.accesses, func(a Access) bool { return a.ID == id })
}

func (m *MemoryStore) AccessesOfClient(_ context.Context, account string) ([]Access, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return filter(m.accesses, func(a Access) bool { return a.Account == account }), nil
}

func (m *MemoryStore) AccessesToCustomer(_ context.Context, customer string) ([]Access, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return filter(m.accesses, func(a Access) bool { return a.Customer == customer }), nil
}

func (m *MemoryStore) RevokeClientAccess(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return change(m.accesses, func(a Access) bool { return a.ID == id }, func(a *Access) {
		if a.RevokedAt == nil {
			a.RevokedAt = &at
		}
	})
}

func (m *MemoryStore) SetClientAccessRights(_ context.Context, id string, r Rights, until *time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return change(m.accesses, func(a Access) bool { return a.ID == id && !a.Owner && a.RevokedAt == nil }, func(a *Access) { a.Rights, a.ExpiresAt = r, until })
}

func (m *MemoryStore) CreateClientInvite(_ context.Context, i Invite) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.invites = append(m.invites, i)
	return nil
}

func (m *MemoryStore) ClientInviteByHash(_ context.Context, hash string) (Invite, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return find(m.invites, func(i Invite) bool { return i.Hash == hash })
}

func (m *MemoryStore) InvitesToCustomer(_ context.Context, customer string) ([]Invite, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return filter(m.invites, func(i Invite) bool { return i.Customer == customer }), nil
}

func (m *MemoryStore) CloseClientInvite(_ context.Context, id string, at time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	err := change(m.invites, func(i Invite) bool { return i.ID == id && i.ClosedAt == nil }, func(i *Invite) { i.ClosedAt = &at })
	return err == nil, nil
}

func (m *MemoryStore) CreateClientToken(_ context.Context, t Token) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tokens = append(m.tokens, t)
	return nil
}

func (m *MemoryStore) ClientTokenByHash(_ context.Context, hash string) (Token, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return find(m.tokens, func(t Token) bool { return t.Hash == hash })
}

func (m *MemoryStore) TokensOfAccess(_ context.Context, access string) ([]Token, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return filter(m.tokens, func(t Token) bool { return t.Access == access }), nil
}

func (m *MemoryStore) SetClientTokenUsed(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return change(m.tokens, func(t Token) bool { return t.ID == id }, func(t *Token) { t.UsedAt = &at })
}

func (m *MemoryStore) RevokeClientToken(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return change(m.tokens, func(t Token) bool { return t.ID == id }, func(t *Token) {
		if t.RevokedAt == nil {
			t.RevokedAt = &at
		}
	})
}

func (m *MemoryStore) OwnedCustomers(_ context.Context, now time.Time) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, a := range m.accesses {
		if a.Owner && a.active(now) {
			out = append(out, a.Customer)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func (m *MemoryStore) SavePortalPage(_ context.Context, p Page) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pages = append(filter(m.pages, func(x Page) bool { return x.Extension != p.Extension || x.Customer != p.Customer }), p)
	slices.SortFunc(m.pages, func(a, b Page) int { return strings.Compare(a.Extension, b.Extension) })
	return nil
}

func (m *MemoryStore) PortalPages(_ context.Context, customer string) ([]Page, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return filter(m.pages, func(p Page) bool { return p.Customer == customer }), nil
}

func (m *MemoryStore) AddPortalNotice(_ context.Context, n Notice) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if slices.ContainsFunc(m.notices, func(x Notice) bool { return x.ID == n.ID }) {
		return false, nil
	}
	m.notices = append(m.notices, n)
	return true, nil
}

func (m *MemoryStore) PortalNotices(_ context.Context, customer string) ([]Notice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := filter(m.notices, func(n Notice) bool { return n.Customer == customer })
	slices.SortStableFunc(out, func(a, b Notice) int { return b.At.Compare(a.At) })
	return out[:min(len(out), MaxNotices)], nil
}

func (m *MemoryStore) PrunePortalNotices(_ context.Context, keep []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.notices = filter(m.notices, func(n Notice) bool { return slices.Contains(keep, n.Extension) })
	return nil
}

func (m *MemoryStore) SaveClientUsage(_ context.Context, u Usage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usage = append(filter(m.usage, func(x Usage) bool { return x.Customer != u.Customer || x.Service != u.Service }), u)
	return nil
}

func (m *MemoryStore) ClientUsage(_ context.Context, customer string) ([]Usage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return filter(m.usage, func(u Usage) bool { return u.Customer == customer }), nil
}

func (m *MemoryStore) PrunePortalPages(_ context.Context, keep []string, before time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pages = filter(m.pages, func(p Page) bool { return slices.Contains(keep, p.Extension) && !p.At.Before(before) })
	return nil
}

func (m *MemoryStore) CreateClientSession(_ context.Context, s Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions == nil {
		m.sessions = map[string]Session{}
	}
	m.sessions[s.Hash] = s
	return nil
}

func (m *MemoryStore) ClientSession(_ context.Context, hash string) (Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[hash]
	if !ok {
		return Session{}, store.ErrNotFound
	}
	return s, nil
}

func (m *MemoryStore) ClientSessions(_ context.Context, account string) ([]Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return filter(slices.Collect(maps.Values(m.sessions)), func(s Session) bool { return s.Account == account }), nil
}

func (m *MemoryStore) UpdateClientSession(_ context.Context, s Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.sessions[s.Hash]; !ok {
		return store.ErrNotFound
	}
	m.sessions[s.Hash] = s
	return nil
}

func (m *MemoryStore) DeleteClientSession(_ context.Context, hash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, hash)
	return nil
}

func (m *MemoryStore) EndClientSessions(_ context.Context, e SessionEnd) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	maps.DeleteFunc(m.sessions, func(_ string, s Session) bool { return e.Ends(s) })
	return nil
}

func (m *MemoryStore) SendEntry(_ context.Context, e Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries = append(m.entries, e)
	return nil
}

func (m *MemoryStore) EntryByID(_ context.Context, id string) (Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return find(m.entries, func(e Entry) bool { return e.ID == id })
}

func (m *MemoryStore) OpenEntries(_ context.Context, customer string, now time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(filter(m.entries, func(e Entry) bool { return e.Customer == customer && !e.Over(now) })), nil
}

func (m *MemoryStore) ActionsOf(_ context.Context, customer string) ([]Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := filter(m.entries, func(e Entry) bool { return e.Customer == customer && e.Extension == "" })
	slices.Reverse(list)
	return list, nil
}

func (m *MemoryStore) TakeEntry(_ context.Context, actions bool, now time.Time) (Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.entries {
		e := &m.entries[i]
		if e.State != EntryWaiting || (e.Extension == "") != actions {
			continue
		}
		if now.Sub(e.CreatedAt) > EntryPatience {
			e.State, e.Values = EntryFailed, nil
			continue
		}
		e.State = EntryRunning
		return *e, nil
	}
	return Entry{}, store.ErrNotFound
}

func (m *MemoryStore) AddClientEvent(_ context.Context, e Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, e)
	return nil
}

func (m *MemoryStore) ClientEvents(_ context.Context, customer string) ([]Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := filter(m.events, func(e Event) bool { return e.Customer == customer })
	slices.Reverse(list)
	return list[:min(len(list), MaxEvents)], nil
}

func (m *MemoryStore) ForgetClientEvents(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = nil
	return nil
}

func (m *MemoryStore) SaveClientTickets(_ context.Context, t Tickets) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tickets = append(filter(m.tickets, func(x Tickets) bool { return x.Customer != t.Customer || x.Source != t.Source }), t)
	return nil
}

func (m *MemoryStore) ClientTickets(_ context.Context, customer string) ([]Tickets, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return filter(m.tickets, func(t Tickets) bool { return t.Customer == customer }), nil
}

func (m *MemoryStore) ForgetClientTickets(_ context.Context, keep []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tickets = filter(m.tickets, func(t Tickets) bool { return slices.Contains(keep, t.Source) })
	return nil
}

func (m *MemoryStore) EndEntry(_ context.Context, e Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.events {
		if x := &m.events[i]; x.ID == e.ID {
			x.State, x.Message, x.EndedAt = e.State, e.Message, e.EndedAt
		}
	}
	e.Values = nil
	for i := range m.entries {
		if m.entries[i].ID == e.ID {
			m.entries[i] = e
		}
	}
	return nil
}

func (m *MemoryStore) InterruptEntries(_ context.Context, actions bool, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.entries {
		if e := &m.entries[i]; e.State == EntryRunning && (e.Extension == "") == actions {
			e.State, e.Values, e.EndedAt = EntryFailed, nil, &now
		}
	}
	return nil
}
