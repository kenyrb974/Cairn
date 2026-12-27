// Package oidc signs a visitor in with an OpenID Connect provider:
// discovery, authorization code with PKCE, and full verification of the
// ID token. Standard library only.
package oidc

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	maxBody    = 1 << 20
	skew       = 2 * time.Minute
	metaTTL    = time.Hour
	keysMinAge = time.Minute // at most one refresh of the keys per minute
)

// Config of one provider.
type Config struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	OAuth        *OAuth // instead of OpenID Connect; Issuer is then only a name
	GroupClaim   string // where the provider says the groups, "" not to ask
}

// Claims are what the provider certifies about the visitor.
type Claims struct {
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	SessionID     string   // of the session at the provider, "" when it does not say
	Groups        []string // with Config.GroupClaim only
}

// IssuerError: a provider answers, but under another address.
type IssuerError struct{ Got, Want string }

func (e *IssuerError) Error() string {
	return fmt.Sprintf("the provider calls itself %q, not %q: use its exact issuer address", e.Got, e.Want)
}

type metadata struct {
	Issuer      string   `json:"issuer"`
	AuthURL     string   `json:"authorization_endpoint"`
	TokenURL    string   `json:"token_endpoint"`
	KeysURL     string   `json:"jwks_uri"`
	UserInfoURL string   `json:"userinfo_endpoint"`
	AuthMethods []string `json:"token_endpoint_auth_methods_supported"`
	Scopes      []string `json:"scopes_supported"`
}

// Client talks to the providers and remembers their metadata and keys. It
// is safe for concurrent use; the zero value is ready.
type Client struct {
	HTTP *http.Client // tests only; nil: 10 s, no redirect
	Now  func() time.Time

	mu    sync.Mutex
	known map[string]*provider // by issuer
}

type provider struct {
	meta   metadata
	metaAt time.Time
	keys   []jwk
	keysAt time.Time
}

var defaultHTTP = &http.Client{
	Timeout:       10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return defaultHTTP
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// CheckConfig is Check for either kind of provider.
func (c *Client) CheckConfig(ctx context.Context, cfg Config) error {
	if cfg.OAuth != nil {
		return c.reachable(ctx, *cfg.OAuth)
	}
	return c.Check(ctx, cfg.Issuer)
}

// Check reads the metadata and the keys of an issuer, to tell a wrong
// address before anyone tries to sign in.
func (c *Client) Check(ctx context.Context, issuer string) error {
	m, err := c.metadata(ctx, issuer)
	if err != nil {
		return err
	}
	keys, err := c.fetchKeys(ctx, m)
	if err == nil && len(keys) == 0 {
		err = errors.New("no usable signing key")
	}
	return err
}

func (c *Client) metadata(ctx context.Context, issuer string) (metadata, error) {
	c.mu.Lock()
	if p := c.known[issuer]; p != nil && c.now().Sub(p.metaAt) < metaTTL {
		defer c.mu.Unlock()
		return p.meta, nil
	}
	c.mu.Unlock()
	if err := checkURL(issuer); err != nil {
		return metadata{}, err
	}
	var m metadata
	if err := c.getJSON(ctx, strings.TrimSuffix(issuer, "/")+"/.well-known/openid-configuration", "", &m); err != nil {
		return metadata{}, err
	}
	if m.Issuer != issuer {
		return metadata{}, &IssuerError{Got: m.Issuer, Want: issuer}
	}
	for _, u := range []string{m.AuthURL, m.TokenURL, m.KeysURL} {
		if err := checkURL(u); err != nil {
			return metadata{}, err
		}
	}
	if m.UserInfoURL != "" {
		if err := checkURL(m.UserInfoURL); err != nil {
			return metadata{}, err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.known == nil {
		c.known = map[string]*provider{}
	}
	p := c.known[issuer]
	if p == nil {
		p = &provider{}
		c.known[issuer] = p
	}
	p.meta, p.metaAt = m, c.now()
	return m, nil
}

// checkURL: https, or http on this machine (a provider next to Cairn).
func checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return fmt.Errorf("invalid address %q", raw)
	}
	h := u.Hostname()
	if u.Scheme == "https" || u.Scheme == "http" && (h == "localhost" || h == "127.0.0.1" || h == "::1") {
		return nil
	}
	return fmt.Errorf("address %q must use https", raw)
}

// Challenge is the PKCE form of a verifier.
func Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// AuthURL is where the browser goes to sign in. state, nonce and verifier
// are random and kept by the caller until the visitor comes back.
func (c *Client) AuthURL(ctx context.Context, cfg Config, state, nonce, verifier string) (string, error) {
	if cfg.OAuth != nil {
		return cfg.OAuth.authURL(cfg, state, verifier)
	}
	m, err := c.metadata(ctx, cfg.Issuer)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(m.AuthURL)
	if err != nil {
		return "", err
	}
	scope := "openid email profile"
	if cfg.GroupClaim != "" && slices.Contains(m.Scopes, "groups") { // others refuse a scope they do not know
		scope += " groups"
	}
	q := u.Query()
	for k, v := range map[string]string{"response_type": "code", "client_id": cfg.ClientID, "redirect_uri": cfg.RedirectURL, "scope": scope,
		"state": state, "nonce": nonce, "code_challenge": Challenge(verifier), "code_challenge_method": "S256"} {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Exchange turns the code of the callback into verified claims.
func (c *Client) Exchange(ctx context.Context, cfg Config, code, nonce, verifier string) (Claims, error) {
	if cfg.OAuth != nil {
		return c.exchangeOAuth(ctx, cfg, code, verifier)
	}
	m, err := c.metadata(ctx, cfg.Issuer)
	if err != nil {
		return Claims{}, err
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {cfg.RedirectURL}, "code_verifier": {verifier}}
	basic := len(m.AuthMethods) == 0 || slices.Contains(m.AuthMethods, "client_secret_basic")
	if !basic {
		form.Set("client_id", cfg.ClientID)
		form.Set("client_secret", cfg.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return Claims{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if basic {
		req.SetBasicAuth(url.QueryEscape(cfg.ClientID), url.QueryEscape(cfg.ClientSecret))
	}
	var tok struct {
		IDToken     string `json:"id_token"`
		AccessToken string `json:"access_token"`
	}
	if err := c.do(req, &tok); err != nil {
		return Claims{}, err
	}
	raw, err := c.verify(ctx, m, cfg, tok.IDToken, nonce)
	if err != nil {
		return Claims{}, fmt.Errorf("id token: %w", err)
	}
	groups, told := groupsOf(raw.all, cfg.GroupClaim)
	if (raw.Email == "" || !told) && m.UserInfoURL != "" && tok.AccessToken != "" {
		var info allClaims
		if err := c.getJSON(ctx, m.UserInfoURL, tok.AccessToken, &info); err != nil {
			return Claims{}, err
		}
		if info.Subject != raw.Subject {
			return Claims{}, errors.New("userinfo is about someone else")
		}
		if raw.Email == "" {
			raw.Email, raw.EmailVerified = info.Email, info.EmailVerified
		}
		if !told {
			groups, _ = groupsOf(info.all, cfg.GroupClaim)
		}
		if raw.Name == "" {
			raw.Name = info.Name
		}
	}
	return Claims{Subject: raw.Subject, Email: strings.ToLower(strings.TrimSpace(raw.Email)), EmailVerified: bool(raw.EmailVerified), Name: raw.Name, SessionID: raw.SessionID, Groups: groups}, nil
}

// groupsOf reads a claim that holds one group or a list, and reports whether
// it is there. Its name may be a path, as "realm_access.roles", or hold dots
// itself, as "https://example.com/groups". Nothing is asked with no name.
func groupsOf(all map[string]any, claim string) (groups []string, told bool) {
	if claim == "" {
		return nil, true
	}
	v, ok := all[claim]
	if !ok {
		v = all
		for _, k := range strings.Split(claim, ".") {
			m, _ := v.(map[string]any)
			v = m[k]
		}
	}
	switch v := v.(type) {
	case string:
		return []string{v}, true
	case []any:
		for _, g := range v {
			if g, ok := g.(string); ok {
				groups = append(groups, g)
			}
		}
		return groups, true
	}
	return nil, false
}

type idClaims struct {
	Issuer        string   `json:"iss"`
	Subject       string   `json:"sub"`
	Audience      audience `json:"aud"`
	Party         string   `json:"azp"`
	Expiry        float64  `json:"exp"`
	IssuedAt      float64  `json:"iat"`
	Nonce         string   `json:"nonce"`
	Email         string   `json:"email"`
	EmailVerified flexBool `json:"email_verified"`
	Name          string   `json:"name"`
	SessionID     string   `json:"sid"`
}

// allClaims also keeps those that have no field, for the groups.
type allClaims struct {
	idClaims
	all map[string]any
}

func (c *allClaims) UnmarshalJSON(b []byte) error {
	return errors.Join(json.Unmarshal(b, &c.idClaims), json.Unmarshal(b, &c.all))
}

// audience is a string or a list.
type audience []string

func (a *audience) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*a = audience{s}
		return nil
	}
	var l []string
	err := json.Unmarshal(b, &l)
	*a = l
	return err
}

// flexBool: some providers send "true" as a string.
type flexBool bool

func (f *flexBool) UnmarshalJSON(b []byte) error {
	*f = string(b) == "true" || string(b) == `"true"`
	return nil
}

func (c *Client) verify(ctx context.Context, m metadata, cfg Config, token, nonce string) (allClaims, error) {
	var claims allClaims
	if err := c.open(ctx, m, token, &claims); err != nil {
		return allClaims{}, err
	}
	now := c.now()
	at := func(v float64) time.Time { return time.Unix(int64(v), 0) }
	switch {
	case claims.Issuer != cfg.Issuer:
		return allClaims{}, errors.New("wrong issuer")
	case !slices.Contains(claims.Audience, cfg.ClientID):
		return allClaims{}, errors.New("made for another application")
	case len(claims.Audience) > 1 && claims.Party != cfg.ClientID, claims.Party != "" && claims.Party != cfg.ClientID:
		return allClaims{}, errors.New("made for another application (azp)")
	case claims.Expiry == 0 || now.After(at(claims.Expiry).Add(skew)):
		return allClaims{}, errors.New("expired")
	case at(claims.IssuedAt).After(now.Add(skew)):
		return allClaims{}, errors.New("issued in the future")
	case nonce == "" || claims.Nonce != nonce:
		return allClaims{}, errors.New("wrong nonce")
	case claims.Subject == "" || len(claims.Subject) > 255:
		return allClaims{}, errors.New("no subject")
	}
	if len(claims.SessionID) > 255 { // never needed to sign in
		claims.SessionID = ""
	}
	return claims, nil
}

// open reads the claims of a token once its signature is checked.
func (c *Client) open(ctx context.Context, m metadata, token string, claims any) error {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return errors.New("missing or malformed")
	}
	var head struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return errors.New("malformed signature")
	}
	if err := errors.Join(decodePart(parts[0], &head), decodePart(parts[1], claims)); err != nil {
		return err
	}
	if head.Alg != "RS256" && head.Alg != "ES256" { // "none" and HMAC included
		return fmt.Errorf("signature algorithm %q not accepted", head.Alg)
	}
	return c.checkSignature(ctx, m, head.Alg, head.Kid, []byte(parts[0]+"."+parts[1]), sig)
}

func decodePart(s string, out any) error {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return errors.New("malformed")
	}
	return json.Unmarshal(raw, out)
}

// --- keys ----------------------------------------------------------------------

type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

func (c *Client) fetchKeys(ctx context.Context, m metadata) ([]jwk, error) {
	var set struct {
		Keys []jwk `json:"keys"`
	}
	if err := c.getJSON(ctx, m.KeysURL, "", &set); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(set.Keys, func(k jwk) bool { return k.Use != "" && k.Use != "sig" || k.Kty != "RSA" && k.Kty != "EC" }), nil
}

func (c *Client) checkSignature(ctx context.Context, m metadata, alg, kid string, signed, sig []byte) error {
	for range 2 {
		c.mu.Lock()
		p := c.known[m.Issuer]
		keys, at := p.keys, p.keysAt
		c.mu.Unlock()
		found := false
		for _, k := range keys {
			if k.Kid != kid || k.Alg != "" && k.Alg != alg {
				continue
			}
			found = true
			if k.verify(alg, signed, sig) {
				return nil
			}
		}
		// An unknown key: the provider may have changed them.
		if found || !at.IsZero() && c.now().Sub(at) < keysMinAge {
			break
		}
		fresh, err := c.fetchKeys(ctx, m)
		if err != nil {
			return err
		}
		c.mu.Lock()
		p.keys, p.keysAt = fresh, c.now()
		c.mu.Unlock()
	}
	return errors.New("signature not valid")
}

func (k jwk) verify(alg string, signed, sig []byte) bool {
	num := func(s string) *big.Int {
		raw, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			return new(big.Int)
		}
		return new(big.Int).SetBytes(raw)
	}
	sum := sha256.Sum256(signed)
	switch {
	case alg == "RS256" && k.Kty == "RSA":
		n, e := num(k.N), num(k.E)
		if n.BitLen() < 2048 || !e.IsInt64() || e.Int64() < 3 || e.Int64() > 1<<31-1 {
			return false
		}
		return rsa.VerifyPKCS1v15(&rsa.PublicKey{N: n, E: int(e.Int64())}, crypto.SHA256, sum[:], sig) == nil
	case alg == "ES256" && k.Kty == "EC" && k.Crv == "P-256" && len(sig) == 64:
		x, errX := base64.RawURLEncoding.DecodeString(k.X)
		y, errY := base64.RawURLEncoding.DecodeString(k.Y)
		if errX != nil || errY != nil || len(x) != 32 || len(y) != 32 {
			return false
		}
		// Refuses a point that is not on the curve.
		pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), slices.Concat([]byte{4}, x, y))
		return err == nil && ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
	}
	return false
}

// --- HTTP ------------------------------------------------------------------------

func (c *Client) getJSON(ctx context.Context, u, bearer string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	return c.do(req, out)
}

// do never puts a response body in an error: it may hold a token.
func (c *Client) do(req *http.Request, out any) error {
	req.Header.Set("Accept", "application/json")
	where := req.URL.Scheme + "://" + req.URL.Host + req.URL.Path
	res, err := c.http().Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the query
		}
		return fmt.Errorf("%s: %w", where, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", where, res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxBody)).Decode(out); err != nil {
		return fmt.Errorf("%s: not the expected JSON", where)
	}
	return nil
}
