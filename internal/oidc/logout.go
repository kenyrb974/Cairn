package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"
)

// Logout asked by the provider (OpenID Connect Back-Channel Logout 1.0):
// its server, not the browser, posts a signed token that names a person,
// one of their sessions, or both.

const (
	logoutEvent    = "http://schemas.openid.net/event/backchannel-logout"
	logoutMaxAge   = 5 * time.Minute // of a token that does not say when it expires
	maxLogoutBytes = 32 << 10
)

// Logout is who is signed out. At least one field is set.
type Logout struct {
	Subject   string
	SessionID string
}

// Ends reports whether a session of subject, opened with sessionID, is
// over. A session whose id the provider never gave ends with its subject.
func (l Logout) Ends(subject, sessionID string) bool {
	if l.SessionID != "" && sessionID != "" {
		return l.SessionID == sessionID
	}
	return l.Subject != "" && l.Subject == subject
}

// VerifyLogout checks a logout token. The same token sent twice is
// accepted: it can only sign out again, and not for long.
func (c *Client) VerifyLogout(ctx context.Context, cfg Config, token string) (Logout, error) {
	m, err := c.metadata(ctx, cfg.Issuer)
	if err != nil {
		return Logout{}, err
	}
	var claims struct {
		idClaims
		ID     string                     `json:"jti"`
		Nonce  json.RawMessage            `json:"nonce"`
		Events map[string]json.RawMessage `json:"events"`
	}
	if err := c.open(ctx, m, token, &claims); err != nil {
		return Logout{}, err
	}
	now := c.now()
	at := func(v float64) time.Time { return time.Unix(int64(v), 0) }
	end := at(claims.Expiry)
	if claims.Expiry == 0 { // providers older than the final text
		end = at(claims.IssuedAt).Add(logoutMaxAge)
	}
	_, event := claims.Events[logoutEvent]
	switch {
	case claims.Issuer != cfg.Issuer:
		return Logout{}, errors.New("wrong issuer")
	case !slices.Contains(claims.Audience, cfg.ClientID):
		return Logout{}, errors.New("made for another application")
	case claims.IssuedAt == 0 || at(claims.IssuedAt).After(now.Add(skew)):
		return Logout{}, errors.New("no issue time, or in the future")
	case now.After(end.Add(skew)):
		return Logout{}, errors.New("expired")
	case !event:
		return Logout{}, errors.New("not a logout token")
	case claims.Nonce != nil: // an id token passed off as a logout token
		return Logout{}, errors.New("a logout token has no nonce")
	case claims.ID == "":
		return Logout{}, errors.New("no token id")
	case claims.Subject == "" && claims.SessionID == "":
		return Logout{}, errors.New("names nobody")
	case len(claims.Subject) > 255 || len(claims.SessionID) > 255:
		return Logout{}, errors.New("name too long")
	}
	return Logout{Subject: claims.Subject, SessionID: claims.SessionID}, nil
}

// ServeLogout answers the server of the provider. end closes the sessions;
// finding none is a success. The error is for the log.
func (c *Client) ServeLogout(w http.ResponseWriter, r *http.Request, cfg Config, end func(Logout) error) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxLogoutBytes)
	l, err := c.VerifyLogout(r.Context(), cfg, r.PostFormValue("logout_token"))
	if err != nil {
		err = fmt.Errorf("logout token: %w", err)
	} else {
		err = end(l)
	}
	w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest) // as the standard wants, whatever failed
		io.WriteString(w, `{"error":"invalid_request","error_description":"nobody was signed out"}`+"\n")
		return err
	}
	w.WriteHeader(http.StatusOK)
	return nil
}
