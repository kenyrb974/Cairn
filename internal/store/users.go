package store

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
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

// User is a console account. The password is kept as a PBKDF2-SHA256 hash.
type User struct {
	Name         string     `json:"name" bson:"name"`
	Roles        []string   `json:"roles" bson:"roles"`
	PasswordHash string     `json:"-" bson:"password_hash"`
	CreatedAt    time.Time  `json:"created_at" bson:"created_at"`
	CreatedBy    string     `json:"created_by" bson:"created_by"`
	DisabledAt   *time.Time `json:"disabled_at,omitempty" bson:"disabled_at,omitempty"`

	// Two-factor login (TOTP). The secret is empty while it is off. It is
	// sealed (package secret); one written by an earlier Cairn is in clear
	// until SealTOTP replaces it.
	TOTPSecret string     `json:"-" bson:"totp_secret,omitempty"`
	TOTPSince  *time.Time `json:"totp_since,omitempty" bson:"totp_since,omitempty"`
	// TOTPLastStep is the time step of the last code accepted: a code is
	// never accepted twice.
	TOTPLastStep int64 `json:"-" bson:"totp_last_step,omitempty"`
	// RecoveryCodes are SHA-256 hashes of single-use codes for a lost phone.
	RecoveryCodes []string `json:"-" bson:"recovery_codes,omitempty"`

	// Identities are the external sign-ins linked to the account. They
	// replace the password, never the roles nor the second factor.
	Identities []Identity `json:"identities,omitempty" bson:"identities,omitempty"`
}

// Identity is someone at an OpenID Connect provider. Issuer and Subject
// name them for good; the address may change hands and is only shown.
type Identity struct {
	Issuer  string    `json:"issuer" bson:"issuer"`
	Subject string    `json:"-" bson:"subject"`
	Email   string    `json:"email,omitempty" bson:"email,omitempty"`
	Since   time.Time `json:"since" bson:"since"`
}

// Identity finds the sign-in linked at a provider.
func (u User) Identity(issuer string) (Identity, bool) {
	for _, i := range u.Identities {
		if i.Issuer == issuer {
			return i, true
		}
	}
	return Identity{}, false
}

// HasTOTP reports whether the account logs in with a second factor.
func (u User) HasTOTP() bool { return u.TOTPSecret != "" }

// SessionStamp changes when the password or the second factor changes,
// which ends the sessions opened before.
func (u User) SessionStamp() string {
	st := u.PasswordHash
	if u.TOTPSince != nil {
		st += "|" + strconv.FormatInt(u.TOTPSince.UnixNano(), 10)
	}
	return st
}

// Can reports whether one of the user's roles gives a permission.
func (u User) Can(perm string) bool {
	return u.DisabledAt == nil && slices.ContainsFunc(u.Roles, func(role string) bool { return RoleCan(role, perm) })
}

// UserStore keeps console accounts. Accounts are disabled, never deleted,
// so the audit log keeps pointing to someone.
type UserStore interface {
	CreateUser(ctx context.Context, u User) error
	UserByName(ctx context.Context, name string) (User, error) // ErrNotFound
	ListUsers(ctx context.Context) ([]User, error)
	SetPassword(ctx context.Context, name, hash string) error
	DisableUser(ctx context.Context, name string, at time.Time) error
	// SetRoles replaces the roles (validated with CheckRoles).
	SetRoles(ctx context.Context, name string, roles []string) error
	// SetTOTP turns the second factor on (secret, since, recovery hashes)
	// or off (empty secret, nil since, nil codes).
	SetTOTP(ctx context.Context, name, secret string, since *time.Time, recovery []string) error
	// SealTOTP replaces the secret, and only it, if it is still old.
	SealTOTP(ctx context.Context, name, old, sealed string) error
	// UseTOTPStep records the step of an accepted code. It reports false
	// when that step, or a later one, was already used (replay).
	UseTOTPStep(ctx context.Context, name string, step int64) (bool, error)
	// UseRecoveryCode removes a recovery code hash; false if absent.
	UseRecoveryCode(ctx context.Context, name, hash string) (bool, error)
	UserByIdentity(ctx context.Context, issuer, subject string) (User, error) // ErrNotFound
	// AddIdentity links an external sign-in: one per provider and account,
	// and one account per identity, ErrIdentityTaken otherwise.
	AddIdentity(ctx context.Context, name string, i Identity) error
	RemoveIdentity(ctx context.Context, name, issuer string) error
}

var (
	ErrUserExists    = errors.New("this account already exists")
	ErrIdentityTaken = errors.New("this external sign-in is already linked")
)

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,31}$`)

const MinPasswordLen = 12

// NewUser validates and hashes. The password is never stored in clear.
func NewUser(name, password string, roles []string, by string, now time.Time) (User, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !nameRe.MatchString(name) {
		return User{}, errors.New("account name: 2 to 32 characters, lowercase letters, digits, dot, dash or underscore")
	}
	roles, err := CheckRoles(roles)
	if err != nil {
		return User{}, err
	}
	h, err := HashPassword(password)
	if err != nil {
		return User{}, err
	}
	return User{Name: name, Roles: roles, PasswordHash: h, CreatedAt: now.UTC().Truncate(time.Millisecond), CreatedBy: by}, nil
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

// NewRecoveryCodes returns n single-use codes (shown once) and their
// SHA-256 hashes (stored). Each code holds about 50 bits.
func NewRecoveryCodes(n int) (codes, hashes []string) {
	for range n {
		c := GeneratePassword()[:11] // "xxxxx-xxxxx"
		codes = append(codes, c)
		hashes = append(hashes, HashRecoveryCode(c))
	}
	return codes, hashes
}

// HashRecoveryCode normalises what was typed (case, spaces) and hashes it.
func HashRecoveryCode(code string) string {
	c := strings.ToLower(strings.Join(strings.Fields(code), ""))
	if len(c) == 10 && !strings.Contains(c, "-") {
		c = c[:5] + "-" + c[5:]
	}
	sum := sha256.Sum256([]byte(c))
	return hex.EncodeToString(sum[:])
}
