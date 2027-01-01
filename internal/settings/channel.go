package settings

import (
	"context"
	"net"
	"net/mail"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/alert"
)

// ChannelTypes can be set in the console.
var ChannelTypes = []string{"discord", "telegram", "ntfy", "email", "webhook"}

// PrepareChannel checks a form and returns the channel ready to be tested
// or saved. An empty secret keeps the stored one.
func (m *Manager) PrepareChannel(in alert.Channel, secret string, isNew bool) (alert.Channel, error) {
	var none alert.Channel
	st := m.State()
	old, exists := st.Channel(in.Name) // a name from cairn.json may hold capitals
	if isNew {
		in.Name = strings.ToLower(strings.TrimSpace(in.Name))
		exists = slices.ContainsFunc(st.Channels, func(c Channel) bool { return strings.EqualFold(c.Name, in.Name) })
	}
	switch {
	case isNew && !nameRe.MatchString(in.Name):
		return none, ErrName
	case isNew && exists:
		return none, ErrExists
	case !isNew && !exists:
		return none, ErrUnknown
	case !isNew:
		in.Type, in.APIURL = old.Type, old.APIURL // api_url only comes from cairn.json
	}
	if !slices.Contains(ChannelTypes, in.Type) {
		return none, ErrType
	}
	if len(in.Events) == 0 {
		return none, ErrEvents
	}
	secret = strings.TrimSpace(secret)
	needs := true
	switch in.Type {
	case "telegram":
		if in.ChatID = strings.TrimSpace(in.ChatID); in.ChatID == "" {
			return none, ErrChat
		}
	case "email":
		in.SMTP, in.Username = strings.TrimSpace(in.SMTP), strings.TrimSpace(in.Username)
		if host, port, err := net.SplitHostPort(in.SMTP); err != nil || host == "" || port == "" {
			return none, ErrSMTP
		}
		for _, a := range append([]string{in.From}, in.To...) {
			if _, err := mail.ParseAddress(a); err != nil {
				return none, ErrEmail
			}
		}
		if len(in.To) == 0 {
			return none, ErrEmail
		}
		needs = in.Username != ""
	}
	if needs && secret == "" {
		if !exists || old.Secret() == "" {
			return none, ErrSecret
		}
		if in.Type == "email" && !strings.EqualFold(old.SMTP, in.SMTP) {
			return none, ErrSecretAgain
		}
		secret = old.Secret()
	}
	switch in.Type {
	case "discord", "webhook":
		// The address holds its own secret, often in the query.
		if u, _, _ := strings.Cut(secret, "?"); checkAddress(u) != nil {
			return none, checkAddress(u)
		}
	case "ntfy":
		ch, err := resolveChannel(in, secret)
		if err != nil {
			return none, ErrNtfy
		}
		return ch, nil
	case "telegram":
		if !printable(secret) || strings.ContainsAny(secret, "/?#") {
			return none, ErrSecretChars
		}
	}
	return resolveChannel(in, secret)
}

// resolveChannel gives a channel its secret, with the checks of cairn.json.
func resolveChannel(ch alert.Channel, secret string) (alert.Channel, error) {
	ch.URLEnv, ch.TokenEnv, ch.PasswordEnv = "", "", ""
	switch ch.Type {
	case "discord", "webhook", "ntfy":
		ch.URLEnv = "secret"
	case "telegram":
		ch.TokenEnv = "secret"
	case "email":
		ch.PasswordEnv = "secret"
	}
	c := alert.Config{Channels: []alert.Channel{ch}}
	err := c.Resolve(func(string) string { return secret })
	return c.Channels[0], err
}

// SaveChannel stores a channel returned by PrepareChannel.
func (m *Manager) SaveChannel(ctx context.Context, ch alert.Channel, version int, by string) error {
	return m.save(ctx, ChannelKey(ch.Name), storedChannel(ch), channelSecrets(ch.Secret()), version, by)
}

func storedChannel(ch alert.Channel) alert.Channel {
	ch.URLEnv, ch.TokenEnv, ch.PasswordEnv = "", "", ""
	return ch
}

func channelSecrets(secret string) secrets {
	if secret == "" {
		return nil
	}
	return secrets{"secret": secret}
}
