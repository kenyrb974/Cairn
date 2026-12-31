package mailer

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/mail"
	"net/smtp"
	"slices"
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
	if got := <-srv.Got; strings.Contains(got, "\r\nBcc:") || !strings.Contains(got, "\r\n.two\r\n") {
		t.Errorf("message: %s", got)
	}
	srv.Refuse(true)
	if err := (Server{Addr: srv.Addr}).Send(context.Background(), m); err == nil {
		t.Error("a refused message is said to be sent")
	}
}

// Some servers refuse letters or lines that others take.
func TestMessageIsPlainASCII(t *testing.T) {
	m := Message{From: "Hébergeur <no-reply@example.com>", To: []string{"b@example.com", "Zoé <z@example.com>"}, Subject: "é", Text: strings.Repeat("é long ", 400)}
	raw := string(m.bytes())
	for l := range strings.SplitSeq(raw, "\r\n") {
		if len(l) > 200 || strings.ContainsFunc(l, func(r rune) bool { return r > '~' || r == '\n' }) {
			t.Errorf("line: %q", l)
		}
	}
	got, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	from, err := got.Header.AddressList("From")
	if err != nil || from[0].Name != "Hébergeur" {
		t.Errorf("from: %v %v", from, err)
	}
	if to, err := got.Header.AddressList("To"); err != nil || len(to) != 2 || to[1].Name != "Zoé" {
		t.Errorf("to: %v %v", to, err)
	}
	if id := got.Header.Get("Message-ID"); !strings.HasSuffix(id, "@example.com>") || id == "<@example.com>" {
		t.Errorf("Message-ID: %q", id)
	}
}

// A server that has only AUTH LOGIN, and refuses a visitor without a name.
func TestSignInWithLogin(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	said := make(chan []string, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		var got []string
		defer func() { said <- got }()
		rd := bufio.NewReader(c)
		answers := []string{"250-test\r\n250 AUTH LOGIN XOAUTH2", "334 VXNlcm5hbWU6", "334 UGFzc3dvcmQ6", "535 no"}
		io.WriteString(c, "220 test\r\n")
		for _, a := range answers {
			line, err := rd.ReadString('\n')
			if err != nil {
				return
			}
			got = append(got, strings.TrimSpace(line))
			io.WriteString(c, a+"\r\n")
		}
	}()
	err = Server{Addr: l.Addr().String(), Username: "cairn", Password: "secret"}.Send(t.Context(), Message{From: "Cairn <a@example.com>", To: []string{"b@example.com"}})
	if err == nil || !strings.Contains(err.Error(), "535") {
		t.Errorf("refused sign-in: %v", err)
	}
	want := []string{"EHLO example.com", "AUTH LOGIN", "Y2Fpcm4=", "c2VjcmV0"}
	if got := <-said; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	if _, _, err := (&loginAuth{host: "smtp.example.com"}).Start(&smtp.ServerInfo{Name: "smtp.example.com"}); err == nil {
		t.Error("the password would travel in clear")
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
