package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// OAuth describes a provider that speaks OAuth 2 without OpenID Connect.
// There is no signed token: Cairn asks the provider itself, over TLS, who the
// visitor is. The last four fields are where its answer says so, as
// "user.id".
type OAuth struct {
	Authorize string   `json:"authorize" bson:"authorize"`
	Token     string   `json:"token" bson:"token"`
	Profile   string   `json:"profile" bson:"profile"`
	Scopes    []string `json:"scopes,omitempty" bson:"scopes,omitempty"`
	Subject   string   `json:"subject" bson:"subject"` // a value that never changes nor passes to someone else
	Email     string   `json:"email,omitempty" bson:"email,omitempty"`
	Verified  string   `json:"verified,omitempty" bson:"verified,omitempty"` // true, or the date it was checked
	Name      string   `json:"name,omitempty" bson:"name,omitempty"`
}

var (
	pathRE  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}(\.[A-Za-z0-9_-]{1,40}){0,5}$`)
	scopeRE = regexp.MustCompile(`^[\x21\x23-\x5b\x5d-\x7e]{1,100}$`)
)

// Validate checks a description whose addresses are complete.
func (o OAuth) Validate() error {
	for _, a := range []string{o.Authorize, o.Token, o.Profile} {
		if err := checkURL(a); err != nil {
			return err
		}
		if len(a) > 500 || strings.ContainsAny(a, "?#") {
			return fmt.Errorf("address %q: too long, or with ? or #", a)
		}
	}
	if !pathRE.MatchString(o.Subject) {
		return errors.New("subject: missing or invalid")
	}
	for _, p := range []string{o.Email, o.Verified, o.Name} {
		if p != "" && !pathRE.MatchString(p) {
			return fmt.Errorf("invalid field %q", p)
		}
	}
	if o.Verified != "" && o.Email == "" {
		return errors.New("verified needs email")
	}
	if len(o.Scopes) > 20 || slices.ContainsFunc(o.Scopes, func(s string) bool { return !scopeRE.MatchString(s) }) {
		return errors.New("scopes: too many, or invalid")
	}
	return nil
}

// Issuer names the provider: two descriptions that identify people by another
// field never share an identity.
func (o OAuth) Issuer() string { return o.Profile + "#" + o.Subject }

func (o OAuth) authURL(cfg Config, state, verifier string) (string, error) {
	if err := o.Validate(); err != nil {
		return "", err
	}
	q := url.Values{"response_type": {"code"}, "client_id": {cfg.ClientID}, "redirect_uri": {cfg.RedirectURL}, "state": {state},
		"code_challenge": {Challenge(verifier)}, "code_challenge_method": {"S256"}}
	if len(o.Scopes) > 0 {
		q.Set("scope", strings.Join(o.Scopes, " "))
	}
	return o.Authorize + "?" + q.Encode(), nil
}

// reachable tells a wrong address: without a token, a provider refuses, but
// answers.
func (c *Client) reachable(ctx context.Context, o OAuth) error {
	if err := o.Validate(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.Profile, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.http().Do(req)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode == http.StatusNotFound || res.StatusCode >= 500 {
		return fmt.Errorf("%s: HTTP %d", o.Profile, res.StatusCode)
	}
	return nil
}

func (c *Client) exchangeOAuth(ctx context.Context, cfg Config, code, verifier string) (Claims, error) {
	o := *cfg.OAuth
	if err := o.Validate(); err != nil {
		return Claims{}, err
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {cfg.RedirectURL}, "code_verifier": {verifier},
		"client_id": {cfg.ClientID}, "client_secret": {cfg.ClientSecret}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.Token, strings.NewReader(form.Encode()))
	if err != nil {
		return Claims{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if err := c.do(req, &tok); err != nil {
		return Claims{}, err
	}
	if tok.AccessToken == "" { // some say so with a 200
		return Claims{}, errors.New("no access token given")
	}
	var raw json.RawMessage
	if err := c.getJSON(ctx, o.Profile, tok.AccessToken, &raw); err != nil {
		return Claims{}, err
	}
	return o.claims(raw)
}

// claims reads the profile. Numbers stay as written: an id may be longer than
// a float64 holds.
func (o OAuth) claims(raw []byte) (Claims, error) {
	var doc any
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	if err := d.Decode(&doc); err != nil {
		return Claims{}, errors.New("profile: not the expected JSON")
	}
	at := func(path string) any {
		if path == "" {
			return nil
		}
		v := doc
		for _, k := range strings.Split(path, ".") {
			m, _ := v.(map[string]any)
			v = m[k]
		}
		return v
	}
	text := func(path string) string { s, _ := at(path).(string); return s }
	c := Claims{Subject: text(o.Subject), Email: strings.ToLower(strings.TrimSpace(text(o.Email))), Name: text(o.Name)}
	if n, ok := at(o.Subject).(json.Number); ok {
		c.Subject = n.String()
	}
	if c.Subject == "" || len(c.Subject) > 255 {
		return Claims{}, fmt.Errorf("profile: no usable %q", o.Subject)
	}
	switch v := at(o.Verified).(type) {
	case bool:
		c.EmailVerified = v
	case string:
		c.EmailVerified = v == "true" || isDate(v)
	}
	c.EmailVerified = c.EmailVerified && c.Email != ""
	return c, nil
}

func isDate(s string) bool {
	if len(s) < len(time.DateOnly) {
		return false
	}
	_, err := time.Parse(time.DateOnly, s[:len(time.DateOnly)])
	return err == nil
}
