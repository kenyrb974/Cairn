package store

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Roles open the spaces of the console. Admin opens everything, including
// accounts and API tokens.
const (
	RoleBilling = "billing" // clients, services, finance, receipts book
	RoleInfra   = "infra"   // servers, nodes, VMs, inventory refresh
	RoleNetwork = "network" // DNS, tunnels
	RoleAdmin   = "admin"   // everything, accounts, API tokens, audit log
)

var Roles = []string{RoleBilling, RoleInfra, RoleNetwork, RoleAdmin}

// User is a console account. The password is kept as a PBKDF2-SHA256 hash.
type User struct {
	Name         string     `json:"name" bson:"name"`
	Roles        []string   `json:"roles" bson:"roles"`
	PasswordHash string     `json:"-" bson:"password_hash"`
	CreatedAt    time.Time  `json:"created_at" bson:"created_at"`
	CreatedBy    string     `json:"created_by" bson:"created_by"`
	DisabledAt   *time.Time `json:"disabled_at,omitempty" bson:"disabled_at,omitempty"`
}

// Can reports whether the user holds a role (admin holds them all).
func (u User) Can(role string) bool {
	return u.DisabledAt == nil && (slices.Contains(u.Roles, RoleAdmin) || slices.Contains(u.Roles, role))
}

// UserStore keeps console accounts. Accounts are disabled, never deleted,
// so the audit log keeps pointing to someone.
type UserStore interface {
	CreateUser(ctx context.Context, u User) error
	UserByName(ctx context.Context, name string) (User, error) // ErrNotFound
	ListUsers(ctx context.Context) ([]User, error)
	SetPassword(ctx context.Context, name, hash string) error
	DisableUser(ctx context.Context, name string, at time.Time) error
}

var ErrUserExists = errors.New("this account already exists")

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,31}$`)

const MinPasswordLen = 12

// NewUser validates and hashes. The password is never stored in clear.
func NewUser(name, password string, roles []string, by string, now time.Time) (User, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !nameRe.MatchString(name) {
		return User{}, errors.New("account name: 2 to 32 characters, lowercase letters, digits, dot, dash or underscore")
	}
	if len(roles) == 0 {
		return User{}, errors.New("an account needs at least one role")
	}
	for _, r := range roles {
		if !slices.Contains(Roles, r) {
			return User{}, fmt.Errorf("unknown role %q (known: %s)", r, strings.Join(Roles, ", "))
		}
	}
	h, err := HashPassword(password)
	if err != nil {
		return User{}, err
	}
	return User{Name: name, Roles: slices.Clone(roles), PasswordHash: h, CreatedAt: now.UTC().Truncate(time.Millisecond), CreatedBy: by}, nil
}

// PBKDF2-SHA256, 600 000 iterations (OWASP 2023 recommendation).
const pbkdf2Iter = 600000

// HashPassword returns "pbkdf2-sha256$<iter>$<salt>$<key>".
func HashPassword(password string) (string, error) {
	if utf8.RuneCountInString(password) < MinPasswordLen {
		return "", fmt.Errorf("password too short: at least %d characters", MinPasswordLen)
	}
	if len(password) > 1024 {
		return "", errors.New("password too long")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, pbkdf2Iter, 32)
	if err != nil {
		return "", err
	}
	enc := base64.RawStdEncoding
	return "pbkdf2-sha256$" + strconv.Itoa(pbkdf2Iter) + "$" + enc.EncodeToString(salt) + "$" + enc.EncodeToString(key), nil
}

// CheckPassword compares in constant time.
func CheckPassword(hash, password string) bool {
	parts := strings.Split(hash, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" || len(password) > 1024 {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 100000 || iter > 10000000 {
		return false
	}
	enc := base64.RawStdEncoding
	salt, err1 := enc.DecodeString(parts[2])
	want, err2 := enc.DecodeString(parts[3])
	if err1 != nil || err2 != nil {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iter, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

// DummyHash makes a failed login on an unknown account cost as much as on
// a known one, so timing does not reveal which accounts exist.
// Computed on first use: hashing costs about 0.2 s.
var DummyHash = sync.OnceValue(func() string {
	h, _ := HashPassword("cairn-dummy-password-never-used")
	return h
})

// GeneratePassword returns a random password of 4 groups of 5 characters
// (about 100 bits), easy to type once before changing it.
func GeneratePassword() string {
	const alphabet = "abcdefghijkmnpqrstuvwxyz23456789" // no l, o, 0, 1
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported systems
	}
	var sb strings.Builder
	for i, c := range b {
		if i > 0 && i%5 == 0 {
			sb.WriteByte('-')
		}
		sb.WriteByte(alphabet[int(c)%len(alphabet)])
	}
	return sb.String()
}
