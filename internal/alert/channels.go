package alert

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/httpx"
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
	Type string `json:"type"`           // discord, telegram, email, webhook
	Name string `json:"name,omitempty"` // defaults to the type
	// Events limits the channel to some kinds: drift, action, source, due, expiry, capacity, extension.
	Events []Kind `json:"events,omitempty"`

	// discord, webhook: the address holds the secret, so it is read from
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
				errs = append(errs, fmt.Errorf("%s: unknown event %q (drift, action, source, due, expiry, capacity, extension)", label, k))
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
			errs = append(errs, fmt.Errorf("%s: unknown type %q (discord, telegram, email, webhook)", label, ch.Type))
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

// postJSON never puts the address in its errors: for Discord and
// webhooks it holds the secret, for Telegram the bot token.
func postJSON(ctx context.Context, client *http.Client, target string, body any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(raw))
	if err != nil {
		return errors.New("invalid address")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Cairn")
	res, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("request failed: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return &httpx.StatusError{Code: res.StatusCode, URL: "POST", Body: strings.TrimSpace(string(msg))}
	}
	io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
	return nil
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
	return postJSON(ctx, d.client, d.url, map[string]any{
		"username":         e.app(),
		"content":          truncate(e.Text(), 2000),
		"allowed_mentions": map[string]any{"parse": []string{}}, // never ping @everyone from source data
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
		"disable_web_page_preview": true,
	})
}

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

// Email sends through an SMTP server: TLS from the start on port 465,
// STARTTLS otherwise. Without TLS, only a server on this machine is
// accepted (the password would travel in clear).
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
	host, port, err := net.SplitHostPort(m.addr)
	if err != nil {
		return err
	}
	tlsConf := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	d := httpx.Dialer(15 * time.Second)
	var conn net.Conn
	if port == "465" {
		conn, err = (&tls.Dialer{NetDialer: d, Config: tlsConf}).DialContext(ctx, "tcp", m.addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", m.addr)
	}
	if err != nil {
		return err
	}
	deadline := time.Now().Add(30 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	conn.SetDeadline(deadline)
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	if port != "465" {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(tlsConf); err != nil {
				return err
			}
		} else if !isLocal(host) {
			return errors.New("the SMTP server offers no STARTTLS: refused, the message would travel in clear")
		}
	}
	if m.username != "" {
		// PlainAuth itself refuses to send the password without TLS,
		// except to localhost.
		if err := c.Auth(smtp.PlainAuth("", m.username, m.password, host)); err != nil {
			return err
		}
	}
	if err := c.Mail(addrOnly(m.from)); err != nil {
		return err
	}
	for _, to := range m.to {
		if err := c.Rcpt(addrOnly(to)); err != nil {
			return err
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(m.message(e)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

func isLocal(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func addrOnly(s string) string {
	if a, err := mail.ParseAddress(s); err == nil {
		return a.Address
	}
	return s
}

// message builds a plain text UTF-8 e-mail. Header values are encoded,
// so source data cannot add headers.
func (m *Email) message(e Event) []byte {
	subject := "[" + e.app() + "] " + e.Title
	if e.Resolved {
		subject = "[" + e.app() + "] Rétabli : " + e.Title
	}
	body := strings.TrimPrefix(e.Text(), "⚠️ ")
	body = strings.TrimPrefix(body, "✅ ")
	body = strings.TrimPrefix(body, "🔔 ")
	body += "\n\n" + e.Time.Format(time.RFC1123Z) + "\n"
	var b bytes.Buffer
	clean := func(s string) string { return strings.NewReplacer("\r", " ", "\n", " ").Replace(s) }
	fmt.Fprintf(&b, "From: %s\r\n", clean(m.from))
	fmt.Fprintf(&b, "To: %s\r\n", clean(strings.Join(m.to, ", ")))
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", clean(subject)))
	fmt.Fprintf(&b, "Date: %s\r\n", e.Time.Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Auto-Submitted: auto-generated\r\n")
	fmt.Fprintf(&b, "MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n")
	for _, l := range strings.Split(body, "\n") {
		b.WriteString(l + "\r\n") // the DATA writer escapes lines that start with a dot
	}
	return b.Bytes()
}
