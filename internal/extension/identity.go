package extension

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/oidc"
)

// Identity describes a sign-in provider that an administrator may offer to
// the customers. It is data: the extension is never asked who someone is, and
// never sees the client secret nor who signs in.
type Identity struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Help  string `json:"help,omitempty"` // where to create the application
	// One of the two. An address may begin with {url}, that the
	// administrator gives: a provider each hoster installs.
	Issuer string      `json:"issuer,omitempty"` // OpenID Connect
	OAuth  *oidc.OAuth `json:"oauth,omitempty"`
}

const (
	maxIdentities = 10
	baseURL       = "{url}"
)

// NeedsURL tells whether the administrator must give an address.
func (i Identity) NeedsURL() bool {
	return slices.ContainsFunc(i.addresses(), func(a string) bool { return strings.HasPrefix(a, baseURL) })
}

func (i Identity) addresses() []string {
	if i.OAuth == nil {
		return []string{i.Issuer}
	}
	return []string{i.OAuth.Authorize, i.OAuth.Token, i.OAuth.Profile}
}

// Hosts are the ones the provider is reached at; {url} for the one given.
func (i Identity) Hosts() []string {
	var out []string
	for _, a := range i.addresses() {
		host := baseURL
		if !strings.HasPrefix(a, baseURL) {
			if u, err := url.Parse(a); err == nil {
				host = u.Host
			}
		}
		if !slices.Contains(out, host) {
			out = append(out, host)
		}
	}
	return out
}

// At completes the addresses with the one given.
func (i Identity) At(base string) (Identity, error) {
	base = strings.TrimSuffix(strings.TrimSpace(base), "/")
	if !i.NeedsURL() {
		base = ""
	} else if u, err := url.Parse(base); err != nil || u.Host == "" || u.User != nil || strings.ContainsAny(base, "?#") {
		return i, errors.New("Adresse du fournisseur : adresse invalide")
	}
	full := func(a string) string {
		if rest, ok := strings.CutPrefix(a, baseURL); ok {
			return base + rest
		}
		return a
	}
	i.Issuer = full(i.Issuer)
	if i.OAuth != nil {
		o := *i.OAuth
		o.Authorize, o.Token, o.Profile = full(o.Authorize), full(o.Token), full(o.Profile)
		i.OAuth = &o
	}
	return i, nil
}

func (i Identity) check() error {
	if (i.Issuer == "") == (i.OAuth == nil) {
		return errors.New("il faut issuer ou oauth, un seul des deux")
	}
	for _, a := range i.addresses() {
		rest, given := strings.CutPrefix(a, baseURL)
		if !given && !strings.HasPrefix(a, "https://") || given && rest != "" && rest[0] != '/' || strings.ContainsAny(rest, "{}?# ") {
			return fmt.Errorf("adresse %q : https:// ou {url}/… attendu, sans ? ni #", cut(a, 80))
		}
	}
	full, err := i.At("https://example.com")
	if err != nil {
		return err
	}
	if full.OAuth != nil {
		return full.OAuth.Validate()
	}
	if u, err := url.Parse(full.Issuer); err != nil || u.Host == "" || u.User != nil || len(full.Issuer) > 500 {
		return errors.New("issuer : adresse invalide")
	}
	return nil
}
