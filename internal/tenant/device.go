package tenant

import (
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/webpush"
)

// PushDevice is a phone or a browser that receives the notifications of an
// account, because its owner asked for it there.
type PushDevice struct {
	ID                   string `bson:"id"`
	webpush.Subscription `bson:"sub"`
	Key                  string `bson:"key"` // PushKey.Public it subscribed to
	Name                 string `bson:"name"`
	Lang                 string `bson:"lang"`
	// Stamp and Provider are those of the session that asked, as in Session:
	// a changed password silences the devices it opened, until their owner
	// signs in there again.
	Stamp    string    `bson:"stamp"`
	Provider string    `bson:"provider,omitempty"`
	Since    time.Time `bson:"since"`
	Proven   time.Time `bson:"proven"` // last time its owner was signed in with Stamp and Provider
}

// MaxDevices per account; the oldest one leaves.
const MaxDevices = 10

// Trusted reports whether the sign-in that opened a device is still good.
// Provider.Recheck is not asked: nobody is there to go back to the provider.
func (d PushDevice) Trusted(set Settings, a Account) bool {
	if d.Stamp != a.Stamp() {
		return false
	}
	if d.Provider == "" {
		return true
	}
	p, ok := set.ProviderByKey(d.Provider)
	return ok && !d.Proven.Before(p.GroupSince) && slices.ContainsFunc(a.Identities, func(i Identity) bool { return i.Provider == d.Provider })
}

// Device finds a device of the account by id.
func (a Account) Device(id string) (PushDevice, bool) {
	for _, d := range a.Devices {
		if d.ID == id && id != "" {
			return d, true
		}
	}
	return PushDevice{}, false
}

// PushTickets is only for devices: the system that holds a ticket writes
// e-mails itself.
const PushTickets = "tickets"

// PushKinds are what a device may be told, all of it unless declined: whoever
// turns notifications on wants some.
var PushKinds = []string{MailServices, MailBackups, MailIncidents, MailNews, PushTickets, MailPages, MailUsage, MailSecurity}

// Offered reports whether the settings give a sense to a kind of
// notification.
func (s Settings) Offered(kind string) bool {
	switch kind {
	case MailSecurity:
		return s.Security
	case MailUsage:
		return s.UsageAlerts
	case MailIncidents:
		return s.Incidents
	case PushTickets:
		return len(s.Tickets) > 0
	}
	return true
}

// PushKey signs the notifications. Devices are tied to it: a new key means
// that each customer has to turn them on again.
type PushKey struct {
	Public        string `bson:"public"`
	SealedPrivate string `bson:"sealed_private"` // package secret
}

func (k PushKey) context() string { return "portal-push:" + k.Public }

// NewPushKey makes a key and seals it.
func NewPushKey(box *secret.Box) (*PushKey, error) {
	key, err := webpush.NewKey()
	if err != nil {
		return nil, err
	}
	out := &PushKey{}
	if out.Public, err = key.Public(); err != nil {
		return nil, err
	}
	private, err := key.Private()
	if err != nil {
		return nil, err
	}
	out.SealedPrivate, err = box.Seal(private, out.context())
	return out, err
}

// Open gives the key itself.
func (k PushKey) Open(box *secret.Box) (*webpush.Key, error) {
	if box == nil {
		return nil, secret.ErrNoKey
	}
	private, err := box.Open(k.SealedPrivate, k.context())
	if err != nil {
		return nil, err
	}
	return webpush.ParseKey(private)
}

// AddDevice puts a device in the list, in place of the same one.
func AddDevice(list []PushDevice, d PushDevice) []PushDevice {
	out := slices.DeleteFunc(slices.Clone(list), func(o PushDevice) bool { return o.ID == d.ID || o.Endpoint == d.Endpoint })
	out = append(out, d)
	return out[max(0, len(out)-MaxDevices):]
}
