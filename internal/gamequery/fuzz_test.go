package gamequery

import (
	"context"
	"net"
	"testing"
	"time"
)

// A game server belongs to a customer: its answer can be anything.
func FuzzAnswer(f *testing.F) {
	f.Add([]byte("\xff\xff\xff\xffI\x11n\x00m\x00f\x00g\x00\x00\x00\x05\x10\x01"), false)
	f.Add([]byte("\xff\xff\xff\xffA\x01\x02\x03\x04"), false)
	f.Add(append(append([]byte("\x1c0123456701234567"), rakMagic...), "\x00\x20MCPE;a;b;100;1.20.1;3;20;x"...), true)
	f.Fuzz(func(t *testing.T, answer []byte, bedrock bool) {
		if len(answer) == 0 || len(answer) > 4096 {
			return
		}
		pc, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Skip(err)
		}
		defer pc.Close()
		go func() {
			buf := make([]byte, 2048)
			for {
				_, from, err := pc.ReadFrom(buf)
				if err != nil {
					return
				}
				_, _ = pc.WriteTo(answer, from)
			}
		}()
		p := Source
		if bedrock {
			p = Bedrock
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		a, err := ask(ctx, p, pc.LocalAddr().(*net.UDPAddr).AddrPort())
		if err == nil && (a.Players < 0 || a.Players > maxPlayers || a.Max < 0 || a.Max > maxPlayers) {
			t.Errorf("%+v", a)
		}
	})
}
