package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// API scopes follow the console spaces. A token only does what its scopes
// allow ("droits minimaux"); ":write" scopes act on real systems.
const (
	ScopeBilling      = "billing"       // customers and finance together
	ScopeBillingWrite = "billing:write" // suspend / unsuspend, ledger entries, payment import
	ScopeInfra        = "infra"         // servers, nodes, VMs, backups, status page
	ScopeInfraWrite   = "infra:write"   // inventory refresh, direct panel action
	ScopeNetwork      = "network"       // DNS, tunnels
	ScopeAudit        = "audit"         // audit log
)

// The finer permissions (perms.go) are scopes too.
var Scopes = []string{ScopeBilling, ScopeBillingWrite, PermCustomers, PermCustomers + writeSuffix, PermFinance, PermFinance + writeSuffix,
	ScopeInfra, ScopeInfraWrite, ScopeNetwork, PermStatus, PermSLA, PermIssues, ScopeAudit, PermExtensions}

// scopePerms: the scopes that open more than their own name, as they did
// before the finer ones existed.
var scopePerms = map[string][]string{
	ScopeBilling:      {PermCustomers, PermFinance, PermIssues},
	ScopeBillingWrite: {PermCustomers + writeSuffix, PermFinance + writeSuffix, PermIssues},
	ScopeInfra:        {PermInfra, PermStatus, PermSLA, PermIssues},
	ScopeInfraWrite:   {PermInfra + writeSuffix, PermStatus, PermSLA, PermIssues},
	ScopeNetwork:      {PermNetwork, PermIssues},
	ScopeAudit:        {PermAudit, PermIssues},
}

// APIToken is stored without its secret: only a SHA-256 of it is kept.
type APIToken struct {
	ID        string     `json:"id" bson:"id"` // public part, shown in lists and the audit log
	Name      string     `json:"name" bson:"name"`
	Scopes    []string   `json:"scopes" bson:"scopes"`
	Hash      string     `json:"-" bson:"hash"`
	CreatedAt time.Time  `json:"created_at" bson:"created_at"`
	CreatedBy string     `json:"created_by" bson:"created_by"`
	ExpiresAt *time.Time `json:"expires_at,omitempty" bson:"expires_at,omitempty"`
	RevokedAt *time.Time `json:"revoked_at,omitempty" bson:"revoked_at,omitempty"`
}

// Has reports whether the token's scopes give a permission. A write
// scope implies reading the same area.
func (t APIToken) Has(perm string) bool {
	var held []string
	for _, s := range t.Scopes {
		if perms, ok := scopePerms[s]; ok {
			held = append(held, perms...)
		} else {
			held = append(held, s)
		}
	}
	return granted(held, perm)
}

// Active reports whether the token may be used at now.
func (t APIToken) Active(now time.Time) bool {
	return t.RevokedAt == nil && (t.ExpiresAt == nil || now.Before(*t.ExpiresAt))
}

// TokenStore keeps API tokens. Tokens are revoked, never deleted, so the
// audit log keeps pointing to something.
type TokenStore interface {
	CreateToken(ctx context.Context, t APIToken) error
	TokenByID(ctx context.Context, id string) (APIToken, error) // ErrNotFound
	ListTokens(ctx context.Context) ([]APIToken, error)
	RevokeToken(ctx context.Context, id string, at time.Time) error // ErrNotFound
}

const tokenPrefix = "cairn_"

// NewToken returns the secret to give to the user once, and the record to
// store. Format: cairn_<id>_<secret>, 8 hex id and 256 random bits.
func NewToken(name string, scopes []string, by string, now time.Time, ttl time.Duration) (string, APIToken, error) {
	if strings.TrimSpace(name) == "" {
		return "", APIToken{}, errors.New("a token needs a name, e.g. the tool that uses it")
	}
	if len(scopes) == 0 {
		return "", APIToken{}, errors.New("a token needs at least one scope")
	}
	for _, s := range scopes {
		if !slices.Contains(Scopes, s) {
			return "", APIToken{}, fmt.Errorf("unknown scope %q (known: %s)", s, strings.Join(Scopes, ", "))
		}
	}
	id, plain, err := newSecret()
	if err != nil {
		return "", APIToken{}, err
	}
	t := APIToken{
		ID:        id,
		Name:      name,
		Scopes:    slices.Clone(scopes),
		CreatedAt: now.UTC().Truncate(time.Millisecond),
		CreatedBy: by,
	}
	t.Hash = hashSecret(plain)
	if ttl > 0 {
		exp := t.CreatedAt.Add(ttl)
		t.ExpiresAt = &exp
	}
	return tokenPrefix + t.ID + "_" + plain, t, nil
}

// newSecret draws the two parts of a token.
func newSecret() (id, secret string, err error) {
	raw := make([]byte, 4+32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	return hex.EncodeToString(raw[:4]), base64.RawURLEncoding.EncodeToString(raw[4:]), nil
}

func hashSecret(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// ParseToken splits a presented token into its id and secret.
func ParseToken(raw string) (id, secret string, ok bool) { return parseToken(raw, tokenPrefix) }

func parseToken(raw, prefix string) (id, secret string, ok bool) {
	rest, ok := strings.CutPrefix(raw, prefix)
	if !ok {
		return "", "", false
	}
	id, secret, ok = strings.Cut(rest, "_")
	if !ok || len(id) != 8 || len(secret) < 40 {
		return "", "", false
	}
	return id, secret, true
}

// Matches compares a presented secret with the stored hash in constant time.
func (t APIToken) Matches(secret string) bool { return matches(secret, t.Hash) }

func matches(secret, hash string) bool {
	return subtle.ConstantTimeCompare([]byte(hashSecret(secret)), []byte(hash)) == 1
}
