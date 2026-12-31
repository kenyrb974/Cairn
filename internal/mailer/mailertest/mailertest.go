// Package mailertest is an SMTP server for tests. It has no TLS, so only
// a client on the same machine accepts it.
package mailertest

import (
	"bufio"
	"io"
	"mime/quotedprintable"
	"net"
	"strings"
	"sync"
)

type Server struct {
	Addr string
	Got  chan string // the messages: headers as they travel, text decoded

	l      net.Listener
	mu     sync.Mutex
	refuse bool
}

func New() *Server {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	s := &Server{Addr: l.Addr().String(), Got: make(chan string, 100), l: l}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return s
}

func (s *Server) Close() { s.l.Close() }

// Refuse makes it turn every message down, or accept them again.
func (s *Server) Refuse(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refuse = on
}

func decoded(m string) string {
	head, body, ok := strings.Cut(m, "\r\n\r\n")
	if !ok || !strings.Contains(head, "quoted-printable") {
		return m
	}
	text, err := io.ReadAll(quotedprintable.NewReader(strings.NewReader(body)))
	if err != nil {
		return m
	}
	return head + "\r\n\r\n" + string(text)
}

func (s *Server) serve(c net.Conn) {
	defer c.Close()
	rd := bufio.NewReader(c)
	say := func(text string) { io.WriteString(c, text+"\r\n") }
	say("220 test")
	var data strings.Builder
	inData := false
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			return
		}
		if inData {
			if line == ".\r\n" {
				inData = false
				s.Got <- decoded(data.String())
				data.Reset()
				say("250 ok")
				continue
			}
			data.WriteString(strings.TrimPrefix(line, ".")) // doubled by the sender
			continue
		}
		words := strings.Fields(strings.ToUpper(line))
		if len(words) == 0 {
			say("500 empty")
			continue
		}
		switch words[0] {
		case "EHLO", "HELO":
			say("250 test")
		case "RCPT":
			s.mu.Lock()
			refuse := s.refuse
			s.mu.Unlock()
			if refuse {
				say("550 no")
			} else {
				say("250 ok")
			}
		case "DATA":
			inData = true
			say("354 go")
		case "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}
