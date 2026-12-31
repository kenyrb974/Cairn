// Package mailer sends plain text e-mails through an SMTP server.
package mailer

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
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
		// PlainAuth itself refuses to send the password without TLS,
		// except to localhost.
		if err := c.Auth(smtp.PlainAuth("", s.Username, s.Password, host)); err != nil {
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

// bytes builds a plain text UTF-8 e-mail. Header values are encoded, so
// source data cannot add headers.
func (m Message) bytes() []byte {
	var b bytes.Buffer
	clean := func(s string) string { return strings.NewReplacer("\r", " ", "\n", " ").Replace(s) }
	fmt.Fprintf(&b, "From: %s\r\n", clean(m.From))
	fmt.Fprintf(&b, "To: %s\r\n", clean(strings.Join(m.To, ", ")))
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", clean(m.Subject)))
	fmt.Fprintf(&b, "Date: %s\r\n", m.Time.Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Auto-Submitted: auto-generated\r\n")
	fmt.Fprintf(&b, "MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n")
	for _, l := range strings.Split(m.Text, "\n") {
		b.WriteString(l + "\r\n") // the DATA writer escapes lines that start with a dot
	}
	return b.Bytes()
}
