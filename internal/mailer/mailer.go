// Package mailer sends plain text e-mails through an SMTP server.
package mailer

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/httpx"
)

// Server is an SMTP server: TLS from the start on port 465, STARTTLS
// otherwise. Without TLS, only a server on this machine is accepted (the
// password would travel in clear).
type Server struct {
	Addr               string // host:port
	Username, Password string // no sign-in without a name
}

type Message struct {
	From    string // an address, or a name and an address
	To      []string
	Subject string
	Text    string
	Time    time.Time
}

func (s Server) Send(ctx context.Context, m Message) error {
	host, port, err := net.SplitHostPort(s.Addr)
	if err != nil {
		return err
	}
	tlsConf := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	d := httpx.Dialer(15 * time.Second)
	var conn net.Conn
	if port == "465" {
		conn, err = (&tls.Dialer{NetDialer: d, Config: tlsConf}).DialContext(ctx, "tcp", s.Addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", s.Addr)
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
	// Without a name, the library says "localhost", which some servers refuse.
	if err := c.Hello(domainOf(m.From)); err != nil {
		return err
	}
	if port != "465" {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(tlsConf); err != nil {
				return err
			}
		} else if !isLocal(host) {
			return errors.New("the SMTP server offers no STARTTLS: refused, the message would travel in clear")
		}
	}
	if s.Username != "" {
		if err := c.Auth(s.auth(c, host)); err != nil {
			return err
		}
	}
	if err := c.Mail(addrOnly(m.From)); err != nil {
		return err
	}
	for _, to := range m.To {
		if err := c.Rcpt(addrOnly(to)); err != nil {
			return err
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(m.bytes()); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	c.Quit() // the message is taken: an error here would send it again
	return nil
}

// auth picks PLAIN, or LOGIN for a server that has only this one. Both
// refuse to send the password without TLS, except to this machine.
func (s Server) auth(c *smtp.Client, host string) smtp.Auth {
	_, offered := c.Extension("AUTH")
	ways := strings.Fields(strings.ToUpper(offered))
	if slices.Contains(ways, "LOGIN") && !slices.Contains(ways, "PLAIN") {
		return &loginAuth{username: s.Username, password: s.Password, host: host}
	}
	return smtp.PlainAuth("", s.Username, s.Password, host)
}

// loginAuth answers the two questions of AUTH LOGIN, the name then the
// password. Their wording differs between servers.
type loginAuth struct {
	username, password, host string
	asked                    int
}

func (a *loginAuth) Start(srv *smtp.ServerInfo) (string, []byte, error) {
	if !srv.TLS && !isLocal(srv.Name) {
		return "", nil, errors.New("unencrypted connection")
	}
	if srv.Name != a.host {
		return "", nil, errors.New("wrong host name")
	}
	return "LOGIN", nil, nil
}

func (a *loginAuth) Next(_ []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	a.asked++
	switch a.asked {
	case 1:
		return []byte(a.username), nil
	case 2:
		return []byte(a.password), nil
	}
	return nil, errors.New("the SMTP server asks for more than a name and a password")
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

// domainOf an address, or localhost when it has none that can be said to a
// server.
func domainOf(s string) string {
	_, d, _ := strings.Cut(addrOnly(s), "@")
	if d == "" || strings.ContainsFunc(d, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "localhost"
	}
	return d
}

// inHeader writes an address with its name encoded: a header is ASCII.
func inHeader(s string) string {
	a, err := mail.ParseAddress(s)
	if err != nil {
		return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
	}
	if a.Name == "" {
		return a.Address
	}
	return a.String()
}

// bytes builds a plain text UTF-8 e-mail. Header values are encoded, so
// source data cannot add headers. The text travels as quoted-printable: any
// server takes it, whatever the letters and the length of its lines.
func (m Message) bytes() []byte {
	var b bytes.Buffer
	clean := func(s string) string { return strings.NewReplacer("\r", " ", "\n", " ").Replace(s) }
	to := make([]string, len(m.To))
	for i, a := range m.To {
		to[i] = inHeader(a)
	}
	fmt.Fprintf(&b, "From: %s\r\n", inHeader(m.From))
	fmt.Fprintf(&b, "To: %s\r\n", strings.Join(to, ", "))
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", clean(m.Subject)))
	fmt.Fprintf(&b, "Date: %s\r\n", m.Time.Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Message-ID: <%s@%s>\r\n", rand.Text(), domainOf(m.From))
	fmt.Fprintf(&b, "Auto-Submitted: auto-generated\r\n")
	fmt.Fprintf(&b, "MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
	w := quotedprintable.NewWriter(&b) // a buffer never fails
	io.WriteString(w, m.Text+"\n")
	w.Close()
	return b.Bytes()
}
