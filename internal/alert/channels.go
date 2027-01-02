package alert

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/mailer"
)

// Config is the "alerts" section of cairn.json.
type Config struct {
	Channels []Channel `json:"channels"`
	// Repeat is how often a problem that lasts is reported again, e.g.
	// "6h". Empty: 6h. "0" only reports when it appears and ends.
	Repeat string `json:"repeat,omitempty"`

	RepeatEvery time.Duration `json:"-"`
}

// Channel is one destination. Secrets are read from the environment.
type Channel struct {
	Type string `json:"type"`           // discord, telegram, ntfy, email, webhook
	Name string `json:"name,omitempty"` // defaults to the type
	// Events limits the channel to some kinds: drift, action, source, due, expiry, capacity, extension.
	Events []Kind `json:"events,omitempty"`

	// discord, ntfy, webhook: the address holds the secret, so it is read from
	// the environment.
	URLEnv string `json:"url_env,omitempty"`
	// telegram
	TokenEnv string `json:"token_env,omitempty"`
	ChatID   string `json:"chat_id,omitempty"`
	APIURL   string `json:"api_url,omitempty"` // self-hosted Bot API server; default https://api.telegram.org
	// email
	SMTP        string   `json:"smtp,omitempty"` // host:port; 465 is TLS from the start, others need STARTTLS
	Username    string   `json:"username,omitempty"`
	PasswordEnv string   `json:"password_env,omitempty"`
	From        string   `json:"from,omitempty"`
	To          []string `json:"to,omitempty"`

	secret string // resolved URL, token or password
}

// Secret is the resolved address, token or password.
func (c Channel) Secret() string { return c.secret }

// SecretNames are the variables the channel reads.
func (c Channel) SecretNames() []string { return []string{c.URLEnv, c.TokenEnv, c.PasswordEnv} }

// Resolve reads the secrets and checks every channel.
func (c *Config) Resolve(getenv func(string) string) error {
	var errs []error
	c.RepeatEvery = 6 * time.Hour
	if c.Repeat != "" {
		d, err := time.ParseDuration(c.Repeat)
		if c.Repeat == "0" {
			d, err = 0, nil
		}
		if err != nil || d < 0 || (d > 0 && d < 10*time.Minute) {
			errs = append(errs, fmt.Errorf("alerts: repeat %q: a duration of at least 10m, or 0", c.Repeat))
		}
		c.RepeatEvery = d
	}
	seen := map[string]bool{}
	for i := range c.Channels {
		ch := &c.Channels[i]
		if ch.Name == "" {
			ch.Name = ch.Type
		}
		label := fmt.Sprintf("alerts: channel %q", ch.Name)
		if seen[ch.Name] {
			errs = append(errs, fmt.Errorf("%s: duplicate name, give each channel a name", label))
		}
		seen[ch.Name] = true
		for _, k := range ch.Events {
			if !slices.Contains(Kinds, k) {
				errs = append(errs, fmt.Errorf("%s: unknown event %q (known: %v)", label, k, Kinds))
			}
		}
		need := func(env, field string) string {
			if env == "" {
				errs = append(errs, fmt.Errorf("%s: missing %s", label, field))
				return ""
			}
			v := getenv(env)
			if v == "" {
				errs = append(errs, fmt.Errorf("%s: environment variable %s is empty", label, env))
			}
			return v
		}
		switch ch.Type {
		case "discord", "webhook":
			ch.secret = need(ch.URLEnv, "url_env")
			if ch.secret != "" {
				if err := httpsOnly(ch.secret); err != nil {
					errs = append(errs, fmt.Errorf("%s: %s: %w", label, ch.URLEnv, err))
				}
			}
		case "ntfy":
			ch.secret = need(ch.URLEnv, "url_env")
			if ch.secret != "" {
				if _, _, err := ntfyTopic(ch.secret); err != nil {
					errs = append(errs, fmt.Errorf("%s: %s: %w", label, ch.URLEnv, err))
				}
			}
		case "telegram":
			ch.secret = need(ch.TokenEnv, "token_env")
			if ch.ChatID == "" {
				errs = append(errs, fmt.Errorf("%s: missing chat_id", label))
			}
			if ch.APIURL != "" {
				if err := httpsOnly(ch.APIURL); err != nil {
					errs = append(errs, fmt.Errorf("%s: api_url: %w", label, err))
				}
			}
		case "email":
			if _, _, err := net.SplitHostPort(ch.SMTP); err != nil {
				errs = append(errs, fmt.Errorf("%s: smtp must be host:port", label))
			}
			if ch.Username != "" {
				ch.secret = need(ch.PasswordEnv, "password_env")
			}
			if _, err := mail.ParseAddress(ch.From); err != nil {
				errs = append(errs, fmt.Errorf("%s: invalid from %q", label, ch.From))
			}
			if len(ch.To) == 0 {
				errs = append(errs, fmt.Errorf("%s: missing to", label))
			}
			for _, to := range ch.To {
				if _, err := mail.ParseAddress(to); err != nil {
					errs = append(errs, fmt.Errorf("%s: invalid address %q", label, to))
				}
			}
		default:
			errs = append(errs, fmt.Errorf("%s: unknown type %q (discord, telegram, ntfy, email, webhook)", label, ch.Type))
		}
	}
	return errors.Join(errs...)
}

// httpsOnly refuses plain http except on this machine, like the sources.
func httpsOnly(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return errors.New("invalid address")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if h := u.Hostname(); h == "localhost" || h == "127.0.0.1" || h == "::1" {
			return nil
		}
	}
	return errors.New("the address must use https")
}

// Notifiers builds the channels of a resolved configuration.
func (c *Config) Notifiers() []Notifier {
	var out []Notifier
	// The address holds a secret: it never follows a redirect.
	client := &http.Client{Timeout: 15 * time.Second, Transport: httpx.Transport(),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, ch := range c.Channels {
		w := wants(ch.Events)
		switch ch.Type {
		case "discord":
			out = append(out, &Discord{name: ch.Name, wants: w, url: ch.secret, client: client})
		case "webhook":
			out = append(out, &Webhook{name: ch.Name, wants: w, url: ch.secret, client: client})
		case "ntfy":
			server, topic, _ := ntfyTopic(ch.secret) // checked by Resolve
			out = append(out, &Ntfy{name: ch.Name, wants: w, server: server, topic: topic, client: client})
		case "telegram":
			api := ch.APIURL
			if api == "" {
				api = "https://api.telegram.org"
			}
			out = append(out, &Telegram{name: ch.Name, wants: w, api: strings.TrimRight(api, "/"), token: ch.secret, chatID: ch.ChatID, client: client})
		case "email":
			out = append(out, &Email{name: ch.Name, wants: w, addr: ch.SMTP, username: ch.Username, password: ch.secret, from: ch.From, to: ch.To})
		}
	}
	return out
}

// --- HTTP channels ------------------------------------------------------------

// maxTries counts the first one. Only a message refused because there were
// too many is sent again: after any other failure it may have arrived.
const maxTries = 3

// postJSON never puts the address in its errors: for Discord and
// webhooks it holds the secret, for Telegram the bot token.
func postJSON(ctx context.Context, client *http.Client, target string, body any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	for try := 1; ; try++ {
		wait, err := postOnce(ctx, client, target, raw)
		if end, ok := ctx.Deadline(); wait <= 0 || try == maxTries || ok && time.Until(end) <= wait {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(wait):
		}
	}
}

// postOnce returns how long to wait when the channel asks to slow down.
func postOnce(ctx context.Context, client *http.Client, target string, raw []byte) (wait time.Duration, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(raw))
	if err != nil {
		return 0, errors.New("invalid address")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Cairn")
	res, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return 0, fmt.Errorf("request failed: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		if res.StatusCode == http.StatusTooManyRequests {
			wait = retryAfter(res.Header.Get("Retry-After"), msg)
		}
		return wait, &httpx.StatusError{Code: res.StatusCode, URL: "POST", Body: strings.TrimSpace(string(msg))}
	}
	io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
	return 0, nil
}

// retryAfter reads the delay from the header, or from the body: Discord puts
// it at the top, in seconds with decimals, Telegram under "parameters".
func retryAfter(header string, body []byte) time.Duration {
	sec, err := strconv.ParseFloat(header, 64)
	if err != nil {
		var b struct {
			RetryAfter float64 `json:"retry_after"`
			Parameters struct {
				RetryAfter float64 `json:"retry_after"`
			} `json:"parameters"`
		}
		json.Unmarshal(body, &b)
		sec = max(b.RetryAfter, b.Parameters.RetryAfter)
	}
	if !(sec > 0) { // also NaN
		return time.Second
	}
	return time.Duration(min(sec, 3600) * float64(time.Second))
}

func truncate(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max-1]) + "…"
}

// Discord posts to a channel webhook (Server settings > Integrations).
type Discord struct {
	name string
	wants
	url    string
	client *http.Client
}

func (d *Discord) Name() string { return d.name }

func (d *Discord) Send(ctx context.Context, e Event) error {
	body := map[string]any{
		"content":          truncate(plainDiscord(e.Text()), 2000),
		"allowed_mentions": map[string]any{"parse": []string{}}, // never ping @everyone from source data
		"flags":            4,                                   // SUPPRESS_EMBEDS: no preview of a link
	}
	// Discord refuses the whole message for a name that holds one of these.
	if name := e.app(); !discordNames.MatchString(name) {
		body["username"] = truncate(name, 80)
	}
	return postJSON(ctx, d.client, d.url, body)
}

var (
	discordNames = regexp.MustCompile(`(?i)discord|clyde`)
	discordMarks = regexp.MustCompile("https?://[^\\s\\\\*~|`<>()\\[\\]]+|[\\\\*_~|`<\\[\\]]")
)

// plainDiscord keeps Discord from reading Markdown in a name that comes from
// a source: __web__ would lose its marks, and [text](address) would hide where
// a link goes. Addresses stay as they are, to remain links.
func plainDiscord(s string) string {
	return discordMarks.ReplaceAllStringFunc(s, func(m string) string {
		if len(m) > 1 {
			return m
		}
		return `\` + m
	})
}

// Telegram sends through a bot (BotFather) to a chat, group or channel.
type Telegram struct {
	name string
	wants
	api           string
	token, chatID string
	client        *http.Client
}

func (t *Telegram) Name() string { return t.name }

func (t *Telegram) Send(ctx context.Context, e Event) error {
	return postJSON(ctx, t.client, t.api+"/bot"+t.token+"/sendMessage", map[string]any{
		"chat_id":                  t.chatID,
		"text":                     truncate(e.Text(), 4096),
		"link_preview_options":     map[string]any{"is_disabled": true},
		"disable_web_page_preview": true, // its name before, for an older self-hosted server
	})
}

// Ntfy sends a notification to the phones and browsers that follow a topic
// of an ntfy server, its own or another.
type Ntfy struct {
	name string
	wants
	server, topic string
	client        *http.Client
}

var topicRe = regexp.MustCompile(`^[-_A-Za-z0-9]{1,64}$`)

// ntfyTopic cuts https://ntfy.example.net/alerts. A user and a password, or
// ":" and an access token, may stand before the host: net/http sends them in
// a header.
func ntfyTopic(raw string) (server, topic string, err error) {
	if err := httpsOnly(raw); err != nil {
		return "", "", err
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", errors.New("invalid address")
	}
	dir, topic := path.Split(strings.TrimSuffix(u.Path, "/"))
	if !topicRe.MatchString(topic) || u.RawQuery != "" || u.Fragment != "" {
		return "", "", errors.New("the address must end with the name of a topic")
	}
	u.Path, u.RawPath = dir, ""
	return u.String(), topic, nil
}

func (n *Ntfy) Name() string { return n.name }

// maxNtfy: above 4096 bytes, ntfy turns the message into a file.
const maxNtfy = 4000

func (n *Ntfy) Send(ctx context.Context, e Event) error {
	// The first line of the text is the title, with a mark that ntfy draws
	// from a tag.
	title, text, _ := strings.Cut(e.Text(), "\n")
	_, title, _ = strings.Cut(title, " ")
	if text == "" {
		title, text = e.app(), strings.TrimPrefix(title, e.app()+" : ")
	}
	if len(text) > maxNtfy {
		text = strings.ToValidUTF8(text[:maxNtfy], "") + "…"
	}
	tag, priority := "warning", 3
	switch {
	case e.Resolved:
		tag = "white_check_mark"
	case e.Kind == KindTest:
		tag = "bell"
	case e.Kind == KindProgress:
		tag, priority = "hourglass_flowing_sand", 2 // no sound
	case slices.Contains(urgent, e.Kind):
		priority = 4
	}
	return postJSON(ctx, n.client, n.server, map[string]any{
		"topic": n.topic, "title": truncate(title, 200), "message": text, "tags": []string{tag}, "priority": priority,
	})
}

// urgent: something customers may feel right now.
var urgent = []Kind{KindSource, KindCheck, KindIncident, KindCapacity}

// Webhook posts the event as JSON, for any other tool.
type Webhook struct {
	name string
	wants
	url    string
	client *http.Client
}

func (w *Webhook) Name() string { return w.name }

func (w *Webhook) Send(ctx context.Context, e Event) error {
	return postJSON(ctx, w.client, w.url, struct {
		Event
		Text string `json:"text"`
	}{e, e.Text()})
}

// --- e-mail ---------------------------------------------------------------------

// Email sends through an SMTP server: see package mailer.
type Email struct {
	name string
	wants
	addr               string
	username, password string
	from               string
	to                 []string
}

func (m *Email) Name() string { return m.name }

func (m *Email) Send(ctx context.Context, e Event) error {
	return mailer.Server{Addr: m.addr, Username: m.username, Password: m.password}.Send(ctx, m.message(e))
}

func (m *Email) message(e Event) mailer.Message {
	subject := "[" + e.app() + "] " + e.Title
	if e.Resolved {
		subject = "[" + e.app() + "] Rétabli : " + e.Title
	}
	body := strings.TrimPrefix(e.Text(), "⚠️ ")
	body = strings.TrimPrefix(body, "✅ ")
	body = strings.TrimPrefix(body, "🔔 ")
	body += "\n\n" + e.Time.Format(time.RFC1123Z) + "\n"
	return mailer.Message{From: m.from, To: m.to, Subject: subject, Text: body, Time: e.Time}
}
