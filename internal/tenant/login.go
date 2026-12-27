package tenant

import (
	"slices"
	"strings"
	"time"
)

// Login is a sign-in to an account, or one refused, shown to its holder.
// Nothing is kept unless the hoster turned Settings.Security on.
type Login struct {
	At       time.Time `bson:"at"`
	How      string    `bson:"how"`                // LoginPassword...
	Provider string    `bson:"provider,omitempty"` // Provider.Key, for LoginExternal
	IP       string    `bson:"ip,omitempty"`
	Device   string    `bson:"device,omitempty"` // Device
	Refused  bool      `bson:"-"`
}

const (
	LoginPassword = "password"
	LoginCode     = "code" // the password, then a second factor
	LoginExternal = "external"
	LoginPasskey  = "passkey" // see Passkey
)

const (
	// MaxLogins and MaxRefused are kept apart: someone guessing passwords
	// must not push the real sign-ins out of the list.
	MaxLogins  = 20
	MaxRefused = 10
	LoginTTL   = 90 * 24 * time.Hour
)

// recentLogins is what is left of a list after one more.
func recentLogins(list []Login, l Login) []Login {
	since := l.At.Add(-LoginTTL)
	list = slices.DeleteFunc(slices.Clone(list), func(x Login) bool { return x.At.Before(since) })
	list = append(list, l)
	return list[max(0, len(list)-l.max()):]
}

func (l Login) max() int {
	if l.Refused {
		return MaxRefused
	}
	return MaxLogins
}

// NewDevice tells whether a sign-in comes from a device this account has not
// used lately. The first one ever kept is no news.
func (a Account) NewDevice(l Login) bool {
	return len(a.Logins) > 0 && !slices.ContainsFunc(a.Logins, func(x Login) bool { return x.Device == l.Device && l.At.Sub(x.At) < LoginTTL })
}

// Device names a browser and its system from the User-Agent header, as
// "Firefox, Windows"; "" when neither is known. It is what the visitor
// says, never a proof.
func Device(agent string) string {
	first := func(names [][2]string) string {
		for _, n := range names {
			if strings.Contains(agent, n[0]) {
				return n[1]
			}
		}
		return ""
	}
	// Order matters: most browsers also name those they imitate.
	browser := first([][2]string{{"Edg", "Edge"}, {"OPR/", "Opera"}, {"SamsungBrowser/", "Samsung Internet"}, {"Firefox/", "Firefox"}, {"FxiOS/", "Firefox"},
		{"CriOS/", "Chrome"}, {"Chrome/", "Chrome"}, {"Safari/", "Safari"}, {"curl/", "curl"}})
	system := first([][2]string{{"iPhone", "iPhone"}, {"iPad", "iPad"}, {"Android", "Android"}, {"Windows", "Windows"}, {"Mac OS X", "macOS"}, {"CrOS", "ChromeOS"}, {"Linux", "Linux"}})
	if browser != "" && system != "" {
		return browser + ", " + system
	}
	return browser + system
}
