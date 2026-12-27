package tenant

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
)

var (
	ErrEmailTaken    = errors.New("Un compte existe déjà avec cette adresse")
	ErrIdentityTaken = errors.New("Cette connexion externe est déjà liée à un compte")
)

// Store keeps the accounts of the portal, apart from those of the
// console. Accesses, invites and tokens are closed, never deleted. A
// missing record is store.ErrNotFound.
type Store interface {
	PortalSettings(ctx context.Context) (Settings, error) // zero value when never saved
	SavePortalSettings(ctx context.Context, s Settings) error

	CreateClient(ctx context.Context, a Account) error // ErrEmailTaken, ErrIdentityTaken
	ClientByID(ctx context.Context, id string) (Account, error)
	ClientByEmail(ctx context.Context, email string) (Account, error)
	ClientByIdentity(ctx context.Context, provider, subject string) (Account, error)
	SetClientPassword(ctx context.Context, id, hash string) error
	// SetClientTOTP turns the second factor on, or off without a secret, and
	// replaces the recovery codes.
	SetClientTOTP(ctx context.Context, id, secret string, since *time.Time, recovery []string) error
	SetClientRecoveryCodes(ctx context.Context, id string, recovery []string) error
	// UseClientTOTPStep and UseClientRecoveryCode are true once for each code.
	UseClientTOTPStep(ctx context.Context, id string, step int64) (bool, error)
	UseClientRecoveryCode(ctx context.Context, id, hash string) (bool, error)
	AddClientIdentity(ctx context.Context, id string, i Identity) error // ErrIdentityTaken
	// FollowClientIdentity writes the name and the address of an account, and
	// the address its identity now has. ErrEmailTaken.
	FollowClientIdentity(ctx context.Context, id, name, email string, i Identity) error
	RemoveClientIdentity(ctx context.Context, id, provider string) error
	// CountLinked counts the accounts linked to a provider, by Provider.Key,
	// and those of them that have no other way in.
	CountLinked(ctx context.Context, provider string) (linked, only int, err error)
	SetClientReadKeys(ctx context.Context, id string, keys []string) error
	SetClientMail(ctx context.Context, id string, kinds []string, lang string, mailed []string) error
	SetClientMailed(ctx context.Context, id string, mailed []string) error
	// AddClientLogin keeps a sign-in among the last ones, see Login.
	AddClientLogin(ctx context.Context, id string, l Login) error
	// ForgetClientLogins erases those before a date, for everyone.
	ForgetClientLogins(ctx context.Context, before time.Time) error
	SetClientAlerts(ctx context.Context, id string, list []UsageAlert) error
	SetClientAlarms(ctx context.Context, id string, list []UsageAlarm) error
	// ClientsToAlert are those with UsageAlerts, or an alarm to close.
	ClientsToAlert(ctx context.Context) ([]Account, error)
	ClientsToMail(ctx context.Context) ([]Account, error) // those with MailKinds
	// SaveClientDevice adds a device, or replaces the one with its id or its
	// address. MaxDevices are kept.
	SaveClientDevice(ctx context.Context, id string, d PushDevice) error
	RemoveClientDevice(ctx context.Context, id, device string) error
	// AddClientPasskey keeps MaxPasskeys. UpdateClientPasskey gives
	// store.ErrNotFound for one that was removed.
	AddClientPasskey(ctx context.Context, id string, p Passkey) error
	UpdateClientPasskey(ctx context.Context, id string, p Passkey) error
	RemoveClientPasskey(ctx context.Context, id, passkey string) error
	SetClientPushOff(ctx context.Context, id string, kinds []string) error
	SetClientPushed(ctx context.Context, id string, keys []string) error
	ClientsToPush(ctx context.Context) ([]Account, error) // those with Devices

	CreateClientAccess(ctx context.Context, a Access) error
	ClientAccess(ctx context.Context, id string) (Access, error)
	AccessesOfClient(ctx context.Context, account string) ([]Access, error) // oldest first
	AccessesToCustomer(ctx context.Context, customer string) ([]Access, error)
	RevokeClientAccess(ctx context.Context, id string, at time.Time) error
	// SetClientAccessRights changes what a collaborator may open, and until
	// when. store.ErrNotFound for an owner, or an access that ended.
	SetClientAccessRights(ctx context.Context, id string, r Rights, until *time.Time) error

	// OwnedCustomers lists, once each, the customers an owner can open now.
	OwnedCustomers(ctx context.Context, now time.Time) ([]string, error)

	// Pages drawn by extensions, written by the console only. See Page.
	SavePortalPage(ctx context.Context, p Page) error // replaces the same one
	PortalPages(ctx context.Context, customer string) ([]Page, error)
	// PrunePortalPages deletes the pages of the extensions not in keep, and
	// those drawn before a date.
	PrunePortalPages(ctx context.Context, keep []string, before time.Time) error

	// Notices of extensions, written by the console only. AddPortalNotice is
	// false when one with this ID is there.
	AddPortalNotice(ctx context.Context, n Notice) (bool, error)
	PortalNotices(ctx context.Context, customer string) ([]Notice, error) // newest first, MaxNotices
	// PrunePortalNotices deletes those of the extensions not in keep.
	PrunePortalNotices(ctx context.Context, keep []string) error

	// SaveClientUsage replaces the measures of a service, for its customer.
	SaveClientUsage(ctx context.Context, u Usage) error
	ClientUsage(ctx context.Context, customer string) ([]Usage, error)

	// Forms sent to extensions and actions, see Entry. The portal sends and
	// reads, the console takes and ends. actions picks one or the other.
	SendEntry(ctx context.Context, e Entry) error
	EntryByID(ctx context.Context, id string) (Entry, error)
	// ActionsOf lists the actions of a customer still kept, newest first.
	ActionsOf(ctx context.Context, customer string) ([]Entry, error)
	OpenEntries(ctx context.Context, customer string, now time.Time) (int, error)
	// TakeEntry gives the oldest one that waits, once, and closes those that
	// waited too long. store.ErrNotFound when there is none.
	TakeEntry(ctx context.Context, actions bool, now time.Time) (Entry, error)
	EndEntry(ctx context.Context, e Entry) error // erases Values
	// InterruptEntries closes those a stopped console had taken: the
	// extension may have done its work.
	InterruptEntries(ctx context.Context, actions bool, now time.Time) error

	// The history, see Event. EndEntry and InterruptEntries also write there
	// how an action ended.
	AddClientEvent(ctx context.Context, e Event) error
	ClientEvents(ctx context.Context, customer string) ([]Event, error) // newest first, MaxEvents
	ForgetClientEvents(ctx context.Context) error                       // all of them

	SaveClientTickets(ctx context.Context, t Tickets) error // replaces those of its customer and source
	ClientTickets(ctx context.Context, customer string) ([]Tickets, error)
	// ForgetClientTickets deletes those of the systems not in keep.
	ForgetClientTickets(ctx context.Context, keep []string) error

	CreateClientInvite(ctx context.Context, i Invite) error
	ClientInviteByHash(ctx context.Context, hash string) (Invite, error)
	InvitesToCustomer(ctx context.Context, customer string) ([]Invite, error)
	// CloseClientInvite uses or cancels an invite, in one atomic write;
	// false when it was already closed.
	CloseClientInvite(ctx context.Context, id string, at time.Time) (bool, error)

	CreateClientToken(ctx context.Context, t Token) error
	ClientTokenByHash(ctx context.Context, hash string) (Token, error)
	TokensOfAccess(ctx context.Context, access string) ([]Token, error)
	RevokeClientToken(ctx context.Context, id string, at time.Time) error
	SetClientTokenUsed(ctx context.Context, id string, at time.Time) error

	// Requests of customers. CloseClientRequest replaces the one still in the
	// state from; false when it no longer is.
	CreateClientRequest(ctx context.Context, r Request) error
	ClientRequest(ctx context.Context, id string) (Request, error)
	RequestsOfCustomer(ctx context.Context, customer string) ([]Request, error) // oldest first
	ClientRequests(ctx context.Context, limit int) ([]Request, error)           // newest first
	CloseClientRequest(ctx context.Context, r Request, from string) (bool, error)

	// Handovers between customers. MoveHandover replaces the one still in the
	// state from; false when it no longer is.
	CreateHandover(ctx context.Context, h Handover) error
	Handover(ctx context.Context, id string) (Handover, error)
	HandoverByHash(ctx context.Context, hash string) (Handover, error)
	HandoversOfCustomer(ctx context.Context, customer string) ([]Handover, error) // given or received, oldest first
	Handovers(ctx context.Context, limit int) ([]Handover, error)                 // newest first
	MoveHandover(ctx context.Context, h Handover, from string) (bool, error)

	// Sessions, by hash. Each may answer ErrNoSessions.
	CreateClientSession(ctx context.Context, s Session) error
	ClientSession(ctx context.Context, hash string) (Session, error)
	ClientSessions(ctx context.Context, account string) ([]Session, error)
	UpdateClientSession(ctx context.Context, s Session) error // never brings back a deleted one: store.ErrNotFound
	DeleteClientSession(ctx context.Context, hash string) error
	EndClientSessions(ctx context.Context, e SessionEnd) error
}

type accessReader interface {
	ClientAccess(ctx context.Context, id string) (Access, error)
}

// Valid reports whether an access opens anything now. A collaborator's
// access also needs that of the owner who gave it, for the same customer.
func Valid(ctx context.Context, st accessReader, a Access, now time.Time) (bool, error) {
	if !a.active(now) {
		return false, nil
	}
	return parentValid(ctx, st, a.Parent, a.Customer, now)
}

func parentValid(ctx context.Context, st accessReader, parent, customer string, now time.Time) (bool, error) {
	if parent == "" {
		return true, nil
	}
	p, err := st.ClientAccess(ctx, parent)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil && p.active(now) && p.Owner && p.Customer == customer, err
}

// ValidAccesses lists what an account may open now.
func ValidAccesses(ctx context.Context, st Store, account string, now time.Time) ([]Access, error) {
	all, err := st.AccessesOfClient(ctx, account)
	if err != nil {
		return nil, err
	}
	var out []Access
	for _, a := range all {
		ok, err := Valid(ctx, st, a, now)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, a)
		}
	}
	return out, nil
}

// OpenInvite finds a pending invite by the secret of its link.
func OpenInvite(ctx context.Context, st Store, secret string, now time.Time) (Invite, error) {
	i, err := st.ClientInviteByHash(ctx, Hash(secret))
	if err != nil {
		return Invite{}, err
	}
	ok, err := parentValid(ctx, st, i.Parent, i.Customer, now)
	if err != nil {
		return Invite{}, err
	}
	if !ok || !i.Pending(now) {
		return Invite{}, store.ErrNotFound
	}
	return i, nil
}

// Member is someone who sees a customer, or was invited to.
type Member struct {
	Access  Access
	Account Account
}

// Members lists the valid accesses to a customer and the pending invites.
func Members(ctx context.Context, st Store, customer string, now time.Time) ([]Member, []Invite, error) {
	accesses, err := st.AccessesToCustomer(ctx, customer)
	if err != nil {
		return nil, nil, err
	}
	var members []Member
	for _, a := range accesses {
		ok, err := Valid(ctx, st, a, now)
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			continue
		}
		acc, err := st.ClientByID(ctx, a.Account)
		if err != nil {
			return nil, nil, err
		}
		members = append(members, Member{a, acc})
	}
	invites, err := st.InvitesToCustomer(ctx, customer)
	if err != nil {
		return nil, nil, err
	}
	var pending []Invite
	for _, i := range invites {
		ok, err := parentValid(ctx, st, i.Parent, i.Customer, now)
		if err != nil {
			return nil, nil, err
		}
		if ok && i.Pending(now) {
			pending = append(pending, i)
		}
	}
	return members, pending, nil
}

// Send keeps a new invite, unless the person already has an access or a
// pending invite, or the customer has too many of them.
func Send(ctx context.Context, st Store, i Invite, now time.Time) error {
	members, pending, err := Members(ctx, st, i.Customer, now)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(members, func(m Member) bool { return m.Account.Email == i.Email }) {
		return ErrMember
	}
	if slices.ContainsFunc(pending, func(p Invite) bool { return p.Email == i.Email }) {
		return ErrInvited
	}
	if len(members)+len(pending) >= MaxInvites {
		return ErrTooMany
	}
	return st.CreateClientInvite(ctx, i)
}

// Refusals shown as they are, in French.
var (
	ErrMember  = errors.New("Cette personne a déjà un accès : à retirer d'abord pour le changer")
	ErrInvited = errors.New("Une invitation est déjà en attente pour cette adresse : à annuler d'abord")
	ErrTooMany = errors.New("Nombre maximal d'accès atteint")
	// ErrUsed: the link was used or cancelled in the meantime.
	ErrUsed = errors.New("Cette invitation n'est plus valable")
)

// Accept turns an invite into an access for an account that exists.
func Accept(ctx context.Context, st Store, i Invite, acc Account, now time.Time) (Access, error) {
	if acc.Email != i.Email {
		return Access{}, errors.New("Cette invitation est destinée à une autre adresse")
	}
	current, err := ValidAccesses(ctx, st, acc.ID, now)
	if err != nil {
		return Access{}, err
	}
	if slices.ContainsFunc(current, func(a Access) bool { return a.Customer == i.Customer }) {
		return Access{}, ErrMember
	}
	ok, err := st.CloseClientInvite(ctx, i.ID, stamp(now))
	if err != nil {
		return Access{}, err
	}
	if !ok {
		return Access{}, ErrUsed
	}
	a := i.Grant(acc.ID, now)
	return a, st.CreateClientAccess(ctx, a)
}

// Join creates the account an invite is for, then accepts it.
func Join(ctx context.Context, st Store, i Invite, name, passwordHash string, ids []Identity, now time.Time) (Account, Access, error) {
	acc := Account{ID: NewID(), Email: i.Email, Name: name, PasswordHash: passwordHash, Identities: ids, CreatedAt: stamp(now)}
	if err := st.CreateClient(ctx, acc); err != nil {
		return Account{}, Access{}, err
	}
	a, err := Accept(ctx, st, i, acc, now)
	return acc, a, err
}
