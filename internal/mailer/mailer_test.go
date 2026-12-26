package mailer

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/mailer/mailertest"
)

func TestSend(t *testing.T) {
	srv := mailertest.New()
	defer srv.Close()
	m := Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "é\r\nBcc: x@evil.example", Text: "one\n.two", Time: time.Now()}
	if err := (Server{Addr: srv.Addr}).Send(context.Background(), m); err != nil {
		t.Fatalf("local server without TLS: %v", err)
	}
	if got := <-srv.Got; strings.Contains(got, "\r\nBcc:") || !strings.Contains(got, "\r\n..two\r\n") {
		t.Errorf("message: %s", got)
	}
	srv.Refuse(true)
	if err := (Server{Addr: srv.Addr}).Send(context.Background(), m); err == nil {
		t.Error("a refused message is said to be sent")
	}
}

// Only a server on this machine may go without STARTTLS.
func TestIsLocal(t *testing.T) {
	for host, want := range map[string]bool{"127.0.0.1": true, "::1": true, "localhost": true, "smtp.example.com": false, "192.0.2.1": false} {
		if isLocal(host) != want {
			t.Errorf("%s: %v", host, !want)
		}
	}
}
