package tenant

import (
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/passkey"
)

// Passkey opens the application again on one phone, once the phone has
// recognised its owner. It continues a sign-in, and never replaces it: it dies
// with the password or the provider that proved who they are.
type Passkey struct {
	ID                 string `bson:"id"`
	passkey.Credential `bson:"key"`
	Name               string    `bson:"name"`
	Stamp              string    `bson:"stamp"`              // as in PushDevice
	Provider           string    `bson:"provider,omitempty"` // as in PushDevice
	Since              time.Time `bson:"since"`
	Proven             time.Time `bson:"proven"` // last full sign-in on this phone
	Used               time.Time `bson:"used,omitempty"`
}

const (
	MaxPasskeys = 10
	// PasskeyTTL is after how long an external provider has to be asked again:
	// Cairn is not told when it closes an account.
	PasskeyTTL = 30 * 24 * time.Hour
)

// Opens reports whether a passkey may still open a session.
func (p Passkey) Opens(set Settings, a Account, now time.Time) bool {
	return set.App && set.Unlocks(p.Provider) && vouched(set, a, p.Stamp, p.Provider, p.Proven) &&
		(p.Provider == "" || now.Before(p.Proven.Add(PasskeyTTL)))
}

// Unlocks reports whether sign-ins by a provider (its Key, "" for a password)
// may be continued by a passkey. Not when the hoster wants it asked every few
// hours.
func (s Settings) Unlocks(provider string) bool {
	if provider == "" {
		return true
	}
	p, ok := s.ProviderByKey(provider)
	return ok && p.Recheck == 0
}

// vouched reports whether the sign-in behind a device is still good.
func vouched(set Settings, a Account, stamp, provider string, proven time.Time) bool {
	if stamp != a.Stamp() {
		return false
	}
	if provider == "" {
		return true
	}
	p, ok := set.ProviderByKey(provider)
	return ok && !proven.Before(p.GroupSince) && slices.ContainsFunc(a.Identities, func(i Identity) bool { return i.Provider == provider })
}

// Passkey finds a passkey of the account by id.
func (a Account) Passkey(id string) (Passkey, bool) {
	for _, p := range a.Passkeys {
		if p.ID == id && id != "" {
			return p, true
		}
	}
	return Passkey{}, false
}
