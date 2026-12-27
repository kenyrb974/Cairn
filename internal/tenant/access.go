// Package tenant separates the customers of a hoster from each other. It
// holds who may open the customer portal and for which billing customer
// (this file), and the only way to read an inventory on their behalf:
// Index.View (view.go), which leaves out everything that is not theirs.
package tenant

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/oidc"
	"github.com/kenyrb974/cairn/internal/webkit"
)

// Sections of the portal that an access opens. The owner of a customer
// account opens them all, and is the only one who manages collaborators.
const (
	SecServices    = "services"
	SecStatistics  = "statistics"
	SecBackups     = "backups"
	SecProtections = "protections"
	SecRestart     = "restart" // acts: see Actions, and those of the backups
	SecPages       = "pages"   // of extensions, through the API: those the access opens
)

const (
	SecBackupMake     = "backups.create"
	SecBackupRestore  = "backups.restore"
	SecBackupDownload = "backups.download"

	SecHistory = "history" // a collaborator reads what was done on their services
)

var Sections = []string{SecServices, SecStatistics, SecBackups, SecProtections, SecRestart, SecBackupMake, SecBackupRestore, SecBackupDownload, SecHistory}

// The pages of an extension have two rights of their own: to see them, and to
// send their forms. They show all the services of the customer, so they mean
// nothing for a collaborator limited to some.
const (
	pageRight = "page:" // then the extension
	sendRight = ":send"
)

var pageRightRE = regexp.MustCompile(`^page:[a-z0-9][a-z0-9.-]{0,99}(:send)?$`)

// SeePage is the section that opens the pages of an extension.
func SeePage(extension string) string { return pageRight + extension }

// SendPage is the one to send their forms.
func SendPage(extension string) string { return pageRight + extension + sendRight }

// PageOf is the extension of such a section.
func PageOf(section string) (extension string, ok bool) {
	return strings.TrimSuffix(strings.TrimPrefix(section, pageRight), sendRight), pageRightRE.MatchString(section)
}

// Sees reports whether the pages of an extension open.
func (r Rights) Sees(extension string) bool {
	return r.Owner || r.AllServices && slices.Contains(r.Sections, SeePage(extension))
}

// Sends reports whether their forms may be sent.
func (r Rights) Sends(extension string) bool {
	return r.Owner || r.Sees(extension) && slices.Contains(r.Sections, SendPage(extension))
}

// gives reports whether a token may have a section.
func (r Rights) gives(section string) bool {
	return r.Can(section) || section == SecPages && r.AllServices && slices.ContainsFunc(r.Sections, isPage)
}

func isPage(section string) bool { _, ok := PageOf(section); return ok }

// Lets says whether the hoster lets customers use a section at all.
func (s Settings) Lets(section string) bool {
	if section == SecHistory {
		return s.History
	}
	for _, a := range Actions {
		if a.Section == section {
			return a.Allowed(s)
		}
	}
	return true
}

// Account signs in to the portal. It gives nothing by itself: see Access.
type Account struct {
	ID           string     `bson:"id"`
	Email        string     `bson:"email"` // lower case, unique
	Name         string     `bson:"name"`
	PasswordHash string     `bson:"password_hash,omitempty"` // empty: external sign-in only
	Identities   []Identity `bson:"identities,omitempty"`
	CreatedAt    time.Time  `bson:"created_at"`
	// ReadKeys are the notifications marked as read.
	// Second factor (TOTP) of a sign-in by password, as in the console. The
	// secret is sealed with the key of the portal, context TOTPContext.
	TOTPSecret    string     `bson:"totp_secret,omitempty"`
	TOTPSince     *time.Time `bson:"totp_since,omitempty"`
	TOTPLastStep  int64      `bson:"totp_last_step,omitempty"`
	RecoveryCodes []string   `bson:"recovery_codes,omitempty"` // store.HashRecoveryCode
	// MailKinds are the notifications wanted by e-mail, MailLang their
	// language, MailedKeys those already sent.
	MailKinds  []string `bson:"mail_kinds,omitempty"`
	MailLang   string   `bson:"mail_lang,omitempty"`
	MailedKeys []string `bson:"mailed_keys,omitempty"`
	ReadKeys   []string `bson:"read_keys,omitempty"`
	// Devices receive notifications, but those of the kinds in PushOff.
	// PushedKeys are those already sent.
	Devices    []PushDevice `bson:"devices,omitempty"`
	PushOff    []string     `bson:"push_off,omitempty"`
	PushedKeys []string     `bson:"pushed_keys,omitempty"`
	Passkeys   []Passkey    `bson:"passkeys,omitempty"` // phones that open the application by themselves
	// UsageAlerts are the limits chosen, UsageAlarms those passed lately.
	UsageAlerts []UsageAlert `bson:"usage_alerts,omitempty"`
	UsageAlarms []UsageAlarm `bson:"usage_alarms,omitempty"`
	// Logins are the last sign-ins, RefusedLogins the last ones refused.
	Logins        []Login `bson:"logins,omitempty"`
	RefusedLogins []Login `bson:"refused_logins,omitempty"`
}

// Identity is a sign-in at an external provider. Subject is the
// provider's own identifier: an e-mail address may change hands.
type Identity struct {
	Provider string    `bson:"provider"` // Provider.ID
	Subject  string    `bson:"subject"`
	Email    string    `bson:"email,omitempty"` // as the provider gave it, for display
	Since    time.Time `bson:"since"`
}

// HasTOTP reports whether the password alone does not open the account.
func (a Account) HasTOTP() bool { return a.TOTPSecret != "" }

// TOTPContext ties the sealed secret to its account.
func (a Account) TOTPContext() string { return "portal-totp:" + a.ID }

// Stamp changes when the password or the second factor does, which ends
// the other sessions. It is kept with them, and says nothing of either.
func (a Account) Stamp() string {
	st := "stamp|" + a.PasswordHash
	if a.TOTPSince != nil {
		st += "|" + strconv.FormatInt(a.TOTPSince.UnixMilli(), 10)
	}
	return Hash(st)
}

// Rights are what an access opens for one customer.
type Rights struct {
	Owner       bool     `bson:"owner"`
	AllServices bool     `bson:"all_services"`       // later ones included
	Services    []string `bson:"services,omitempty"` // SourceRef strings, when not all
	Sections    []string `bson:"sections,omitempty"`
}

// OwnerRights open everything a customer has.
func OwnerRights() Rights { return Rights{Owner: true, AllServices: true, Sections: Sections} }

// Can reports whether the access opens a section.
func (r Rights) Can(section string) bool { return r.Owner || slices.Contains(r.Sections, section) }

func (r Rights) service(ref string) bool {
	return r.Owner || r.AllServices || slices.Contains(r.Services, ref)
}

// Access lets an account see one billing customer.
type Access struct {
	ID       string `bson:"id"`
	Account  string `bson:"account"`
	Customer string `bson:"customer"` // SourceRef string
	Rights   `bson:"rights"`
	// Parent is the access of the owner who invited this collaborator, ""
	// when the hoster gave it. When the parent ends, so does this one.
	Parent    string     `bson:"parent,omitempty"`
	CreatedAt time.Time  `bson:"created_at"`
	CreatedBy string     `bson:"created_by"`
	ExpiresAt *time.Time `bson:"expires_at,omitempty"`
	RevokedAt *time.Time `bson:"revoked_at,omitempty"`
}

func (a Access) active(now time.Time) bool {
	return a.RevokedAt == nil && (a.ExpiresAt == nil || now.Before(*a.ExpiresAt))
}

// Invite is a link that gives an access once. Only the hash of its secret
// is kept.
type Invite struct {
	ID       string `bson:"id"`
	Hash     string `bson:"hash"`
	Email    string `bson:"email"`
	Customer string `bson:"customer"`
	Rights   `bson:"rights"`
	Parent   string `bson:"parent,omitempty"`
	// AccessUntil limits the access, ExpiresAt the link.
	AccessUntil *time.Time `bson:"access_until,omitempty"`
	CreatedAt   time.Time  `bson:"created_at"`
	CreatedBy   string     `bson:"created_by"`
	ExpiresAt   time.Time  `bson:"expires_at"`
	ClosedAt    *time.Time `bson:"closed_at,omitempty"` // used or cancelled
}

func (i Invite) Pending(now time.Time) bool { return i.ClosedAt == nil && now.Before(i.ExpiresAt) }

// Token opens the client API with, at most, the rights of the access it
// was made from.
type Token struct {
	ID        string     `bson:"id"`
	Hash      string     `bson:"hash"`
	Name      string     `bson:"name"`
	Access    string     `bson:"access"`
	Account   string     `bson:"account"`
	Sections  []string   `bson:"sections"`
	CreatedAt time.Time  `bson:"created_at"`
	ExpiresAt time.Time  `bson:"expires_at"`
	RevokedAt *time.Time `bson:"revoked_at,omitempty"`
	UsedAt    *time.Time `bson:"used_at,omitempty"` // to the hour
}

func (t Token) Active(now time.Time) bool { return t.RevokedAt == nil && now.Before(t.ExpiresAt) }

const (
	InviteTTL    = 7 * 24 * time.Hour
	MaxTokens    = 10 // active ones, per access
	MaxTokenDays = 365
	maxSections  = 100
	MaxInvites   = 20 // pending ones plus collaborators, per customer
	tokenPrefix  = "cairnc_"
)

// NewID returns a random public identifier.
func NewID() string { return webkit.Token()[:16] }

// Hash is how the secrets of links and tokens are kept: they hold 256
// random bits, so a plain SHA-256 is enough and can be looked up.
func Hash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// NewInvite returns the secret to put in the link, and the record to keep.
func NewInvite(email, customer string, r Rights, parent, by string, now time.Time) (string, Invite, error) {
	email, err := CleanEmail(email)
	if err != nil {
		return "", Invite{}, err
	}
	if err := r.check(); err != nil {
		return "", Invite{}, err
	}
	secret := webkit.Token()
	now = stamp(now)
	return secret, Invite{ID: NewID(), Hash: Hash(secret), Email: email, Customer: customer, Rights: r, Parent: parent,
		CreatedAt: now, CreatedBy: by, ExpiresAt: now.Add(InviteTTL)}, nil
}

func (r Rights) check() error {
	if r.Owner {
		return nil
	}
	if len(r.Sections) == 0 || len(r.Sections) > maxSections || slices.ContainsFunc(r.Sections, func(s string) bool { return !slices.Contains(Sections, s) && !isPage(s) }) {
		return errors.New("Pages : au moins une à cocher")
	}
	if !r.AllServices && slices.ContainsFunc(r.Sections, isPage) {
		return errors.New("Les pages supplémentaires montrent tous vos services : choisissez « Tous, y compris les prochains », ou décochez-les")
	}
	if !r.AllServices && len(r.Services) == 0 {
		return errors.New("Services : au moins un à cocher")
	}
	return nil
}

// Check is for the rights given to a collaborator.
func (r Rights) Check() error {
	if r.Owner {
		return errors.New("Un collaborateur ne peut pas être titulaire")
	}
	return r.check()
}

// Grant is the access an invite gives.
func (i Invite) Grant(account string, now time.Time) Access {
	return Access{ID: NewID(), Account: account, Customer: i.Customer, Rights: i.Rights, Parent: i.Parent,
		CreatedAt: stamp(now), CreatedBy: i.CreatedBy, ExpiresAt: i.AccessUntil}
}

// NewToken returns the token to show once, and the record to keep.
func NewToken(a Access, name string, sections []string, days int, now time.Time) (string, Token, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "" || utf8.RuneCountInString(name) > 64:
		return "", Token{}, errors.New("Nom du jeton : à remplir, 64 caractères au plus")
	case days < 1 || days > MaxTokenDays:
		return "", Token{}, errors.New("Durée du jeton : de 1 à 365 jours")
	case len(sections) == 0:
		return "", Token{}, errors.New("Pages : au moins une à cocher")
	}
	for _, s := range sections {
		if s != SecPages && !slices.Contains(Sections, s) || !a.gives(s) {
			return "", Token{}, errors.New("Impossible de donner plus que son propre accès")
		}
	}
	secret := tokenPrefix + webkit.Token()
	now = stamp(now)
	return secret, Token{ID: NewID(), Hash: Hash(secret), Name: name, Access: a.ID, Account: a.Account, Sections: slices.Clone(sections),
		CreatedAt: now, ExpiresAt: now.AddDate(0, 0, days)}, nil
}

// Narrow is the access as seen through a token: never more than either.
func (t Token) Narrow(a Access) Access {
	all := a.Rights
	a.Rights = Rights{AllServices: all.Owner || all.AllServices, Services: all.Services}
	for _, s := range t.Sections {
		if all.gives(s) {
			a.Sections = append(a.Sections, s)
		}
	}
	return a
}

// stamp keeps what MongoDB keeps: milliseconds, UTC.
func stamp(t time.Time) time.Time { return t.UTC().Truncate(time.Millisecond) }

// CleanEmail validates an address and gives the form it is compared in.
func CleanEmail(raw string) (string, error) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	a, err := mail.ParseAddress(raw)
	if err != nil || a.Address != raw || len(raw) > 254 {
		return "", errors.New("Adresse e-mail invalide")
	}
	return raw, nil
}

// CleanName validates the name shown for an account.
func CleanName(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || utf8.RuneCountInString(raw) > 80 || strings.ContainsAny(raw, "\r\n") {
		return "", errors.New("Nom : à remplir, 80 caractères au plus")
	}
	return raw, nil
}

// --- settings ----------------------------------------------------------------

// Settings are made in the console and read by the portal.
type Settings struct {
	Open      bool       `bson:"open"` // closed until the hoster opens it
	Title     string     `bson:"title"`
	PublicURL string     `bson:"public_url"`        // https://clients.example.com, without a path
	Support   string     `bson:"support,omitempty"` // where customers ask for help: an address or a link
	Providers []Provider `bson:"providers,omitempty"`
	Theme     string     `bson:"theme,omitempty"` // brand.Themes; "" for the first one
	// Themes are those added to Cairn's own.
	Themes []brand.ThemeFile `bson:"themes,omitempty"`
	Mode   string            `bson:"mode,omitempty"` // brand.Modes; customers may choose another
	Panels []Panel           `bson:"panels,omitempty"`
	Mail   *Mail             `bson:"mail,omitempty"` // nil: no e-mail is sent
	// Letters are the e-mails the hoster wrote instead of Cairn's own.
	Letters []CustomLetter `bson:"letters,omitempty"`
	// Requests lets the owners ask for a server to be brought from another
	// hoster: see Request.
	Requests bool `bson:"requests,omitempty"`
	// BackupRequests lets them ask for a backup kept elsewhere than on the
	// panel to be put back.
	BackupRequests bool `bson:"backup_requests,omitempty"`
	// Handovers lets the owners give a service to another customer: see
	// Handover.
	Handovers bool `bson:"handovers,omitempty"`
	// HandoverPaid refuses those of a suspended or overdue service, and
	// HandoverDays those of a service younger than that.
	HandoverPaid bool `bson:"handover_paid,omitempty"`
	HandoverDays int  `bson:"handover_days,omitempty"`
	// Restart lets the customers restart their servers: see ActionRestart.
	Restart bool `bson:"restart,omitempty"`
	// What the customers do of the backups their panel keeps.
	BackupMake     bool `bson:"backup_make,omitempty"`
	BackupRestore  bool `bson:"backup_restore,omitempty"`
	BackupDownload bool `bson:"backup_download,omitempty"`
	// Export lets the owners have their whole server in one archive, databases
	// included. It needs BackupDownload.
	Export bool `bson:"export,omitempty"`
	// SecondFactor asks every account that signs in by password to have one.
	// An external sign-in follows the rules of its provider.
	SecondFactor bool `bson:"second_factor,omitempty"`
	// Security shows customers their open sessions and last sign-ins, with
	// the address and the device. Off, none of it is written down.
	Security bool `bson:"security,omitempty"`
	// UsageAlerts lets customers choose limits for their servers and be
	// warned when they are passed: see UsageAlert.
	UsageAlerts bool `bson:"usage_alerts,omitempty"`
	// History keeps what customers do in the portal for a year: see Event.
	History bool `bson:"history,omitempty"`
	// NoMembers stops owners from inviting collaborators, or giving more to
	// those they have.
	NoMembers bool `bson:"no_members,omitempty"`
	// Incidents tells customers which of their services a public incident or
	// maintenance reaches.
	Incidents bool `bson:"incidents,omitempty"`
	// Tickets are the systems whose tickets are listed to the owners, with the
	// address of the page where customers write there.
	Tickets []Panel `bson:"tickets,omitempty"`
	// App offers the portal as an application to install on a phone, with
	// notifications signed by PushKey. The key stays when App is off.
	App     bool     `bson:"app,omitempty"`
	PushKey *PushKey `bson:"push_key,omitempty"`
	// Links lead to the other sites of the hoster. nil: never chosen, a
	// distribution may have its own; empty: none is wanted.
	Links []Shortcut `bson:"links"`
}

// Panel is where customers open a game panel. Cairn itself may reach it at
// another address, which they must not see.
type Panel struct {
	Source string `bson:"source"` // PanelSource of its servers
	URL    string `bson:"url"`    // without a final slash
}

// PanelSource names the panel of a server, as "system:instance".
func PanelSource(s core.Server) string { return s.Ref.System + ":" + s.Ref.Instance }

const DefaultTitle = "Espace client"

// KindSite is the hoster's own site, where the customer is already signed
// in: see package portal, site.go.
const KindSite = "site"

// Provider is somewhere else customers may sign in: an OpenID Connect
// provider, or the site of the hoster.
type Provider struct {
	ID     string `bson:"id"`             // in addresses, never changes
	Kind   string `bson:"kind,omitempty"` // "" for OpenID Connect, or KindSite
	Label  string `bson:"label"`
	Issuer string `bson:"issuer"` // for a site, the page that sends the customer back
	// Origin is the first address of a site that moved, "" when it never
	// did. Its linked accounts are known by it: see Key.
	Origin string `bson:"origin,omitempty"`
	// Billing is the billing system whose customer numbers a site gives,
	// as "system:instance".
	Billing      string `bson:"billing,omitempty"`
	ClientID     string `bson:"client_id"`
	SealedSecret string `bson:"sealed_secret"` // package secret, context SecretContext
	// MatchEmail opens the portal, without an invitation, to someone whose
	// address the provider has verified and that is the one of exactly one
	// customer. Only for a provider that checks addresses itself.
	MatchEmail bool `bson:"match_email"`
	// Follow copies the name and the address of the provider into the account
	// at each sign-in.
	Follow bool `bson:"follow,omitempty"`
	// Group lets in only its members, as told by GroupClaim. OpenID Connect
	// only. Sessions opened before GroupSince did not go through this rule.
	Group      string    `bson:"group,omitempty"`
	GroupClaim string    `bson:"group_claim,omitempty"`
	GroupSince time.Time `bson:"group_since,omitempty"`
	// Recheck is after how many hours a session goes back to the provider, 0
	// for never.
	Recheck int `bson:"recheck,omitempty"`
	// OAuth, for a provider without OpenID Connect. It is a copy: the
	// extension that described it cannot change it afterwards.
	OAuth *oidc.OAuth `bson:"oauth,omitempty"`
}

// SecretContext ties a sealed secret to its provider and its address.
func (p Provider) SecretContext() string {
	to := "portal-oidc:" + p.ID + ":" + p.Issuer
	if p.OAuth != nil {
		to += ":" + p.OAuth.Token // where the secret is sent
	}
	return to
}

// Key names the provider in the accounts linked to it. It holds the
// address: another provider set up later under the same id may use the
// same subject for someone else. An administrator who says that a site is
// still the same one keeps its first address here, in Origin.
func (p Provider) Key() string {
	from := cmp.Or(p.Origin, p.Issuer)
	if p.Kind == KindSite { // its numbers only mean something in one billing system
		from += "|" + p.Billing
	}
	return p.ID + "@" + Hash(from)[:16]
}

// Move gives a site another address and keeps the accounts linked to it.
// Only someone may decide it: nothing tells Cairn that it is the same site.
// The secret is tied to the address, and has to be sealed again.
func (p *Provider) Move(to string) {
	from := cmp.Or(p.Origin, p.Issuer)
	p.Issuer, p.Origin = to, from
	if to == from {
		p.Origin = ""
	}
}

// Claim is where the provider says the groups, "" when nobody asks.
func (p Provider) Claim() string {
	if p.Group == "" {
		return ""
	}
	return cmp.Or(p.GroupClaim, DefaultGroupClaim)
}

// Admits reports whether someone in these groups may come in.
func (p Provider) Admits(groups []string) bool {
	return p.Group == "" || slices.Contains(groups, p.Group)
}

// Keeps reports whether a session it opened may go on without asking it
// again.
func (p Provider) Keeps(created, now time.Time) bool {
	return !created.Before(p.GroupSince) && (p.Recheck == 0 || now.Before(created.Add(time.Duration(p.Recheck)*time.Hour)))
}

// Provider finds a provider by id.
func (s Settings) Provider(id string) (Provider, bool) {
	for _, p := range s.Providers {
		if p.ID == id {
			return p, true
		}
	}
	return Provider{}, false
}

// ProviderByKey finds a provider that is still there, by Provider.Key.
func (s Settings) ProviderByKey(key string) (Provider, bool) {
	for _, p := range s.Providers {
		if p.Key() == key {
			return p, true
		}
	}
	return Provider{}, false
}

// Offers reports whether a provider is still there, by Provider.Key.
func (s Settings) Offers(key string) bool {
	_, ok := s.ProviderByKey(key)
	return ok
}

// TicketURL is where the server of a site asks for the way in.
func (s Settings) TicketURL(provider string) string {
	return s.PublicURL + "/connexion/externe/" + url.PathEscape(provider) + "/lien"
}

// StartURL begins a sign-in: what a button on another site points to.
func (s Settings) StartURL(provider string) string {
	return s.PublicURL + "/connexion/externe/" + url.PathEscape(provider)
}

// CallbackURL is what to register at the provider.
func (s Settings) CallbackURL(provider string) string {
	return s.PublicURL + "/connexion/externe/" + url.PathEscape(provider) + "/retour"
}

// LogoutURL is where its server tells that someone signed out there.
func (s Settings) LogoutURL(provider string) string {
	return s.PublicURL + "/connexion/externe/" + url.PathEscape(provider) + "/deconnexion"
}

const (
	DefaultGroupClaim = "groups"
	MaxRecheck        = 12 // hours: a session lasts no longer anyway
)

var providerID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// Check cleans and checks a provider made in a form, but its secret.
func (p *Provider) Check() error {
	p.ID, p.Label, p.Issuer, p.ClientID = strings.TrimSpace(p.ID), strings.TrimSpace(p.Label), strings.TrimSpace(p.Issuer), strings.TrimSpace(p.ClientID)
	p.Group, p.GroupClaim = strings.TrimSpace(p.Group), strings.TrimSpace(p.GroupClaim)
	switch {
	case !providerID.MatchString(p.ID):
		return errors.New("Nom court : 32 caractères au plus, en minuscules, chiffres ou tirets")
	case p.Label == "" || utf8.RuneCountInString(p.Label) > 40:
		return errors.New("Nom affiché : à remplir, 40 caractères au plus")
	case p.Kind == KindSite && p.Billing == "":
		return errors.New("Facturation : choix inconnu")
	case p.Kind != KindSite && (p.ClientID == "" || len(p.ClientID) > 256):
		return errors.New("Identifiant client : à remplir")
	case p.Group != "" && (p.Kind == KindSite || p.OAuth != nil):
		return errors.New("Groupe : ce fournisseur n'en donne pas")
	case utf8.RuneCountInString(p.Group) > 200 || strings.ContainsFunc(p.Group, unicode.IsControl):
		return errors.New("Groupe : 200 caractères au plus, sur une ligne")
	case len(p.GroupClaim) > 200 || strings.ContainsFunc(p.GroupClaim, unicode.IsSpace):
		return errors.New("Champ du groupe : sans espace, 200 caractères au plus")
	case p.Recheck < 0 || p.Recheck > MaxRecheck:
		return errors.New("Redemander au fournisseur : de 0 à 12 heures")
	}
	if p.Kind == KindSite {
		if u, err := url.Parse(p.Issuer); err != nil || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("Adresse du fournisseur : sans « ? » ni « # »")
		}
	}
	if err := CheckURL(p.Issuer); err != nil {
		return fmt.Errorf("Adresse du fournisseur : %w", err)
	}
	return nil
}

// Validate cleans and checks the settings made in a form.
func (s *Settings) Validate() error {
	s.Title, s.Support = strings.TrimSpace(s.Title), strings.TrimSpace(s.Support)
	if s.Title == "" {
		s.Title = DefaultTitle
	}
	if utf8.RuneCountInString(s.Title) > 60 || strings.ContainsAny(s.Title, "\r\n") {
		return errors.New("Titre : 60 caractères au plus")
	}
	if s.Support != "" {
		if _, err := CleanEmail(s.Support); err != nil {
			if u, err := url.Parse(s.Support); err != nil || u.Scheme != "https" || u.Host == "" || len(s.Support) > 300 {
				return errors.New("Contact : une adresse e-mail ou un lien https")
			}
		}
	}
	if s.Theme != "" && brand.ThemeOf(s.Theme, s.Themes...).ID != s.Theme {
		return errors.New("Thème : choix inconnu")
	}
	if s.Mode != "" && !slices.Contains(brand.Modes, s.Mode) {
		return errors.New("Affichage : choix inconnu")
	}
	s.PublicURL = strings.TrimSuffix(strings.TrimSpace(s.PublicURL), "/")
	if s.PublicURL != "" {
		if err := CheckURL(s.PublicURL); err != nil {
			return fmt.Errorf("Adresse publique : %w", err)
		}
		if u, _ := url.Parse(s.PublicURL); u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("Adresse publique : sans chemin, par exemple https://clients.example.com")
		}
	}
	var err error
	if s.Panels, err = cleanPanels(s.Panels, "Adresse du panel"); err != nil {
		return err
	}
	if s.Tickets, err = cleanPanels(s.Tickets, "Page des tickets"); err != nil {
		return err
	}
	links, err := CleanShortcuts(s.Links)
	if err != nil {
		return err
	}
	s.Links = links
	if s.HandoverDays < 0 || s.HandoverDays > 3650 {
		return errors.New("Âge minimum d'un service cédé : entre 0 et 3650 jours")
	}
	if s.Open && s.PublicURL == "" {
		return errors.New("Adresse publique : à remplir avant d'ouvrir l'espace client")
	}
	return nil
}

func cleanPanels(list []Panel, label string) ([]Panel, error) {
	var out []Panel
	for _, p := range list {
		if p.URL = strings.TrimRight(strings.TrimSpace(p.URL), "/"); p.URL == "" {
			continue // no link to this one
		}
		if err := CheckURL(p.URL); err != nil {
			return nil, fmt.Errorf("%s : %w", label, err)
		}
		if u, _ := url.Parse(p.URL); u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || len(p.URL) > 300 {
			return nil, errors.New(label + " : sans « ? » ni « # », par exemple https://panel.example.com")
		}
		out = append(out, p)
	}
	return out, nil
}

// CheckURL accepts https, and http on this machine only.
func CheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return errors.New("adresse invalide")
	}
	local := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return errors.New("elle doit commencer par https://")
	}
	return nil
}
