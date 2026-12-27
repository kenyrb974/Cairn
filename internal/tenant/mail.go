package tenant

import (
	"context"
	"errors"
	"fmt"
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

// Letter is an e-mail to a customer, in plain text. Whatever comes from
// elsewhere (names, titles) is only ever text in it.
type Letter struct{ Subject, Text string }

// oneLine: a name must not draw lines of its own in a letter.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// InviteLetter gives the link of an invitation.
func InviteLetter(lang, name, link string, expires string) Letter {
	name = oneLine(name)
	if lang == "en" {
		return Letter{"Your access to " + name, fmt.Sprintf("Hello,\n\nYou are invited to the customer area of %s. Open this link to create your access:\n\n%s\n\nIt works once, until %s. If you were not expecting this message, ignore it.\n", name, link, expires)}
	}
	return Letter{"Votre accès à " + name, fmt.Sprintf("Bonjour,\n\nVoici une invitation à l'espace client de %s. Suivez ce lien pour créer votre accès :\n\n%s\n\nIl sert une fois, jusqu'au %s. Si vous n'attendiez pas ce message, ignorez-le.\n", name, link, expires)}
}

// ResetLetter gives the link to choose a new password.
func ResetLetter(lang, name, link string) Letter {
	name = oneLine(name)
	if lang == "en" {
		return Letter{"New password for " + name, fmt.Sprintf("Hello,\n\nSomeone asked for a new password for your access to %s. If it was you, choose it here, within the hour:\n\n%s\n\nOtherwise, ignore this message: your password does not change.\n", name, link)}
	}
	return Letter{"Nouveau mot de passe pour " + name, fmt.Sprintf("Bonjour,\n\nUn nouveau mot de passe a été demandé pour votre accès à %s. Si c'est vous, choisissez-le ici, dans l'heure :\n\n%s\n\nSinon, ignorez ce message : votre mot de passe ne change pas.\n", name, link)}
}

// NoPasswordLetter answers the same request for an account that only
// signs in elsewhere.
func NoPasswordLetter(lang, name, link string) Letter {
	name = oneLine(name)
	if lang == "en" {
		return Letter{"Signing in to " + name, fmt.Sprintf("Hello,\n\nSomeone asked for a new password for your access to %s. It has none: sign in with the external service you use, from this page:\n\n%s\n\nIf it was not you, ignore this message.\n", name, link)}
	}
	return Letter{"Connexion à " + name, fmt.Sprintf("Bonjour,\n\nUn nouveau mot de passe a été demandé pour votre accès à %s. Il n'en a pas : connectez-vous avec le service externe que vous utilisez, depuis cette page :\n\n%s\n\nSi ce n'est pas vous, ignorez ce message.\n", name, link)}
}

// NewsLetter tells what is new in Mes notifications.
func NewsLetter(lang, name, page, account string, lines []string) Letter {
	name = oneLine(name)
	var list strings.Builder
	for _, l := range lines {
		list.WriteString("- " + oneLine(l) + "\n")
	}
	if lang == "en" {
		return Letter{"News about your services at " + name, fmt.Sprintf("Hello,\n\n%s\nDetails: %s\n\nTo stop receiving these messages: %s\n", list.String(), page, account)}
	}
	return Letter{"Du nouveau sur vos services chez " + name, fmt.Sprintf("Bonjour,\n\n%s\nLe détail : %s\n\nPour ne plus recevoir ces messages : %s\n", list.String(), page, account)}
}

// SignInLetter tells of a sign-in from a device never seen before.
func SignInLetter(lang, name, device, ip string, at time.Time, page string) Letter {
	name, device = oneLine(name), oneLine(device)
	when := at.UTC().Format("2006-01-02 15:04 UTC")
	if lang == "en" {
		return Letter{"New sign-in to " + name, fmt.Sprintf("Hello,\n\nYour access to %s was opened from a new device.\n\nDevice: %s\nIP address: %s\nDate: %s\n\nIf it was you, there is nothing to do. Otherwise, close this session and change your password:\n\n%s\n", name, device, ip, when, page)}
	}
	return Letter{"Nouvelle connexion à " + name, fmt.Sprintf("Bonjour,\n\nVotre accès à %s a été ouvert depuis un nouvel appareil.\n\nAppareil : %s\nAdresse IP : %s\nDate : %s\n\nSi c'était vous, il n'y a rien à faire. Sinon, fermez cette session et changez votre mot de passe :\n\n%s\n", name, device, ip, when, page)}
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
)

var MailKinds = []string{MailServices, MailBackups, MailNews, MailUsage, MailSecurity}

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
