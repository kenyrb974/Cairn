package settings

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/oidc"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// SignIn lets the team sign in to the console with OpenID Connect
// providers. It says who may be asked, never who may enter: that is the
// identities linked to the accounts (store.Identity).
type SignIn struct {
	URL       string           `json:"url"` // of the console: a host name, or ConsolePath under it
	Providers []SignInProvider `json:"providers,omitempty"`
}

// ConsolePath is where the console answers on a name shared with the
// customer portal.
const ConsolePath = "/admin"

type SignInProvider struct {
	ID       string `json:"id"` // in addresses, never changes
	Label    string `json:"label"`
	Issuer   string `json:"issuer"`
	ClientID string `json:"client_id"`
	// ClientSecret is sealed apart. Empty: it could not be read.
	ClientSecret string `json:"-"`
}

var (
	ErrSignInURL    = UserError("Enregistre d'abord l'adresse de la console.")
	ErrSignInIssuer = UserError("Ce fournisseur est déjà ajouté : retire d'abord l'ancien.")
	ErrSignInUsed   = UserError("Retire d'abord les fournisseurs : ils ont besoin de l'adresse de la console.")

	errIssuer    = UserError("Le fournisseur répond, mais se donne une autre adresse : recopie exactement son « issuer », barre oblique finale comprise.")
	errNoOpenID  = UserError("Cette adresse ne répond pas comme un fournisseur OpenID Connect : vérifie-la. Le détail est dans le journal du serveur cairn web.")
	errOpenIDTLS = UserError("Le certificat de cette adresse n'est pas reconnu par la machine de Cairn.")
)

// Provider finds a usable provider.
func (s SignIn) Provider(id string) (SignInProvider, bool) {
	i := slices.IndexFunc(s.Providers, func(p SignInProvider) bool { return p.ID == id && p.ClientSecret != "" })
	if i < 0 || s.URL == "" {
		return SignInProvider{}, false
	}
	return s.Providers[i], true
}

// CallbackURL is what to register at a provider.
func (s SignIn) CallbackURL(id string) string { return s.URL + "/connexion/externe/" + id + "/retour" }

// LogoutURL is where its server tells that someone signed out there.
func (s SignIn) LogoutURL(id string) string {
	return s.URL + "/connexion/externe/" + id + "/deconnexion"
}

// Config is what package oidc needs for one of the providers.
func (s SignIn) Config(p SignInProvider) oidc.Config {
	return oidc.Config{Issuer: p.Issuer, ClientID: p.ClientID, ClientSecret: p.ClientSecret, RedirectURL: s.CallbackURL(p.ID)}
}

// signIn reads the stored setting. Without its secrets the providers are
// still listed, so that they can be removed.
func (m *Manager) signIn(v store.Setting) (SignIn, error) {
	var s SignIn
	sec, err := m.open(v)
	if jerr := json.Unmarshal([]byte(v.Value), &s); jerr != nil {
		return SignIn{}, jerr
	}
	for i := range s.Providers {
		s.Providers[i].ClientSecret = sec.get(s.Providers[i].ID)
	}
	return s, err
}

func (m *Manager) saveSignIn(ctx context.Context, s SignIn, version int, by string) error {
	sec := secrets{}
	for _, p := range s.Providers {
		if p.ClientSecret != "" {
			sec[p.ID] = p.ClientSecret
		}
	}
	return m.save(ctx, KeySignIn, s, sec, version, by)
}

// PrepareSignInURL checks the address of the console.
func (m *Manager) PrepareSignInURL(raw string) (string, error) {
	raw, under := strings.CutSuffix(strings.TrimSuffix(strings.TrimSpace(raw), "/"), ConsolePath)
	check := tenant.Settings{PublicURL: raw} // same rules as the customer portal
	if err := check.Validate(); err != nil {
		return "", UserError(err.Error())
	}
	if under && check.PublicURL == "" {
		check.PublicURL = ConsolePath // refused: no host name
		return "", UserError(check.Validate().Error())
	}
	if check.PublicURL == "" && len(m.State().SignIn.Providers) > 0 {
		return "", ErrSignInUsed
	}
	if under {
		return check.PublicURL + ConsolePath, nil
	}
	return check.PublicURL, nil
}

// SaveSignInURL stores an address returned by PrepareSignInURL.
func (m *Manager) SaveSignInURL(ctx context.Context, url string, version int, by string) error {
	s := m.State().SignIn
	s.URL = url
	return m.saveSignIn(ctx, s, version, by)
}

// PrepareProvider checks the form of a new provider.
func (m *Manager) PrepareProvider(p SignInProvider) (SignInProvider, error) {
	check := tenant.Provider{ID: p.ID, Label: p.Label, Issuer: p.Issuer, ClientID: p.ClientID}
	if err := check.Check(); err != nil {
		return p, UserError(err.Error())
	}
	p.ID, p.Label, p.Issuer, p.ClientID = check.ID, check.Label, check.Issuer, check.ClientID
	p.ClientSecret = strings.TrimSpace(p.ClientSecret)
	s := m.State().SignIn
	switch {
	case s.URL == "":
		return p, ErrSignInURL
	case p.ClientSecret == "":
		return p, ErrSecret
	case !printable(p.ClientSecret):
		return p, ErrSecretChars
	case slices.ContainsFunc(s.Providers, func(x SignInProvider) bool { return x.ID == p.ID }):
		return p, ErrExists
	case slices.ContainsFunc(s.Providers, func(x SignInProvider) bool { return x.Issuer == p.Issuer }):
		return p, ErrSignInIssuer
	}
	return p, nil
}

// AddProvider stores a provider returned by PrepareProvider.
func (m *Manager) AddProvider(ctx context.Context, p SignInProvider, version int, by string) error {
	s := m.State().SignIn
	s.Providers = append(slices.Clone(s.Providers), p)
	return m.saveSignIn(ctx, s, version, by)
}

// RemoveProvider forgets a provider and its secret. The identities linked
// to the accounts stay, and work again if the same address comes back.
func (m *Manager) RemoveProvider(ctx context.Context, id string, version int, by string) error {
	s := m.State().SignIn
	n := len(s.Providers)
	s.Providers = slices.DeleteFunc(slices.Clone(s.Providers), func(p SignInProvider) bool { return p.ID == id })
	if len(s.Providers) == n {
		return ErrUnknown
	}
	return m.saveSignIn(ctx, s, version, by)
}

// ExplainProvider is Explain for a provider that does not answer well.
func ExplainProvider(err error) error {
	var issuer *oidc.IssuerError
	if errors.As(err, &issuer) {
		return errIssuer
	}
	switch e := Explain(err); e {
	case errOther, errNotFound:
		return errNoOpenID
	case errCert:
		return errOpenIDTLS
	default:
		return e
	}
}
