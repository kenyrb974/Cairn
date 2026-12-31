package mailer

import (
	"bufio"
	"context"
	"io"
	"net"
	"strings"
	"testing"
)

// A server that hangs up once it has the message has it all the same: an
// error would have the caller send it again.
func TestServerHangsUpAfterTheMessage(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		io.WriteString(c, "220 test\r\n")
		rd, body := bufio.NewReader(c), false
		for {
			line, err := rd.ReadString('\n')
			switch {
			case err != nil:
				return
			case body && line == ".\r\n":
				io.WriteString(c, "250 taken\r\n")
				return
			case body:
			case strings.HasPrefix(line, "DATA"):
				body = true
				io.WriteString(c, "354 go\r\n")
			default:
				io.WriteString(c, "250 ok\r\n")
			}
		}
	}()
	if err := (Server{Addr: l.Addr().String()}).Send(context.Background(), Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "s", Text: "b"}); err != nil {
		t.Error(err)
	}
}
