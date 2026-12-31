package mailer

import (
	"os"
	"testing"
	"time"
)

// CAIRN_TEST_SMTP=mail.example.com:587 sends one message through a real
// server, with CAIRN_TEST_SMTP_USER and CAIRN_TEST_SMTP_PASSWORD if it asks
// for them. SSL_CERT_FILE names the authority of a throwaway server.
func TestLive(t *testing.T) {
	addr := os.Getenv("CAIRN_TEST_SMTP")
	if addr == "" {
		t.Skip("set CAIRN_TEST_SMTP to the host:port of a throwaway mail server")
	}
	s := Server{Addr: addr, Username: os.Getenv("CAIRN_TEST_SMTP_USER"), Password: os.Getenv("CAIRN_TEST_SMTP_PASSWORD")}
	m := Message{From: "Cairn é <cairn@example.com>", To: []string{"ops@example.com"}, Subject: "Essai : sauvegarde échouée", Text: "Première ligne é\n.point", Time: time.Now()}
	if err := s.Send(t.Context(), m); err != nil {
		t.Fatal(err)
	}
}
