package tenant

import (
	"context"
	"errors"
	"net"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/mailer"
	"github.com/kenyrb974/cairn/internal/secret"
)

// Mail is how the portal writes to customers. Without it nothing is sent,
// and links are given by hand.
type Mail struct {
	Server         string `bson:"server"` // host:port
	From           string `bson:"from"`
	Username       string `bson:"username,omitempty"`
	SealedPassword string `bson:"sealed_password,omitempty"` // package secret, context SecretContext
}

// SecretContext ties the password to its server: changing the address
// must not send it elsewhere.
func (m Mail) SecretContext() string { return "portal-mail:" + m.Server + ":" + m.Username }

// Check cleans and checks what was typed, but the password.
func (m *Mail) Check() error {
	m.Server, m.Username = strings.ToLower(strings.TrimSpace(m.Server)), strings.TrimSpace(m.Username)
	host, port, err := net.SplitHostPort(m.Server)
	if n, perr := strconv.Atoi(port); err != nil || host == "" || perr != nil || n < 1 || n > 65535 || strings.ContainsAny(host, " /\r\n") || len(m.Server) > 260 {
		return errors.New("Serveur d'envoi : son nom et son port, par exemple smtp.example.com:587")
	}
	if m.From, err = CleanEmail(m.From); err != nil {
		return errors.New("Adresse d'envoi : adresse e-mail invalide")
	}
	if utf8.RuneCountInString(m.Username) > 254 || strings.ContainsAny(m.Username, "\r\n") {
		return errors.New("Identifiant du serveur d'envoi : trop long")
	}
	return nil
}

// Send writes to one customer, under the name of the hoster.
func (m Mail) Send(ctx context.Context, box *secret.Box, name, to string, l Letter, now time.Time) error {
	srv := mailer.Server{Addr: m.Server, Username: m.Username}
	if m.SealedPassword != "" {
		if box == nil {
			return secret.ErrNoKey
		}
		var err error
		if srv.Password, err = box.Open(m.SealedPassword, m.SecretContext()); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return srv.Send(ctx, mailer.Message{From: (&mail.Address{Name: name, Address: m.From}).String(), To: []string{to}, Subject: l.Subject, Text: l.Text, Time: now})
}

// TestLetter goes to the team, to try the settings.
func TestLetter(name string) Letter {
	return Letter{"Essai d'envoi de " + oneLine(name), "L'espace client peut envoyer des e-mails.\n\nThe customer portal can send e-mails.\n"}
}

// What customers may be written about. Each is off until they choose it:
// the billing system often writes to them already.
const (
	MailServices = "services"
	MailBackups  = "backups"
	MailNews     = "news"
	MailUsage    = "usage"    // only offered with Settings.UsageAlerts
	MailSecurity = "security" // only offered with Settings.Security
	// MailIncidents is for those that reach their services, without the other
	// news. Only offered with Settings.Incidents.
	MailIncidents = "incidents"
	// MailRequests is for the answers of the team. Only offered when customers
	// may ask for something.
	MailRequests = "requests"
	// MailPages is for the notices of extensions. Only offered to who has a
	// page of one.
	MailPages = "pages"
)

var MailKinds = []string{MailServices, MailBackups, MailIncidents, MailNews, MailRequests, MailPages, MailUsage, MailSecurity}

// CleanMailKinds keeps the known ones, once each.
func CleanMailKinds(kinds []string) []string {
	var out []string
	for _, k := range MailKinds {
		if slices.Contains(kinds, k) {
			out = append(out, k)
		}
	}
	return out
}
