package gamequery

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
)

func udp(t *testing.T, answer func(ask []byte) []byte) netip.AddrPort {
	t.Helper()
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := c.ReadFrom(buf)
			if err != nil {
				return
			}
			if out := answer(buf[:n]); out != nil {
				c.WriteTo(out, from)
			}
		}
	}()
	return netip.MustParseAddrPort(c.LocalAddr().String())
}

func minecraft(t *testing.T, status string) netip.AddrPort {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			var size [1]byte
			io.ReadFull(c, size[:])
			hello := make([]byte, int(size[0])+2)
			io.ReadFull(c, hello)
			if hello[0] == 0 && bytes.HasSuffix(hello, []byte{1, 1, 0}) {
				body := append(binary.AppendUvarint([]byte{0}, uint64(len(status))), status...)
				c.Write(append(binary.AppendUvarint(nil, uint64(len(body))), body...))
			}
			c.Close()
		}
	}()
	return netip.MustParseAddrPort(l.Addr().String())
}

func sourceInfo(players, places, bots byte) []byte {
	return append([]byte("\xff\xff\xff\xffI\x11My \xffserver\x00de_dust2\x00csgo\x00Game\x00\xda\x02"), players, places, bots, 'd', 'l', 0, 1)
}

func fivem(t *testing.T, code int, body string) netip.AddrPort {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/dynamic.json" {
			t.Errorf("asked for %s", r.URL)
		}
		if code == http.StatusFound {
			w.Header().Set("Location", "/elsewhere")
		}
		w.WriteHeader(code)
		io.WriteString(w, body)
	}))
	t.Cleanup(s.Close)
	return netip.MustParseAddrPort(strings.TrimPrefix(s.URL, "http://"))
}

func bedrock(text string) func([]byte) []byte {
	return func(ask []byte) []byte {
		if len(ask) != 33 || ask[0] != 1 || !bytes.Equal(ask[9:25], rakMagic) {
			return nil
		}
		out := append([]byte{0x1c}, ask[1:9]...)
		out = append(append(out, make([]byte, 8)...), rakMagic...)
		return append(binary.BigEndian.AppendUint16(out, uint16(len(text))), text...)
	}
}

func TestAsk(t *testing.T) {
	var challenged atomic.Int32
	for name, c := range map[string]struct {
		p    Protocol
		addr netip.AddrPort
		want string
	}{
		"minecraft":           {Minecraft, minecraft(t, `{"version":{"name":"1.21"},"players":{"max":20,"online":3,"sample":[{"name":"Zoe"}]},"favicon":"`+strings.Repeat("A", 60_000)+`"}`), "{3 20}"},
		"minecraft, hidden":   {Minecraft, minecraft(t, `{"description":"starting"}`), ""},
		"minecraft, nonsense": {Minecraft, minecraft(t, `{"players":{"max":-5,"online":-1}}`), ""},
		"minecraft, too many": {Minecraft, minecraft(t, `{"players":{"max":20,"online":2000000000}}`), ""},
		"minecraft, places":   {Minecraft, minecraft(t, `{"players":{"max":2147483647,"online":2}}`), "{2 0}"},
		"source": {Source, udp(t, func(ask []byte) []byte {
			if !bytes.HasSuffix(ask, []byte("\x01\x02\x03\x04")) {
				challenged.Add(1)
				return []byte("\xff\xff\xff\xffA\x01\x02\x03\x04")
			}
			return sourceInfo(12, 64, 2)
		}), "{10 64}"},
		"source, no challenge": {Source, udp(t, func([]byte) []byte { return sourceInfo(1, 16, 0) }), "{1 16}"},
		"source, endless":      {Source, udp(t, func([]byte) []byte { return []byte("\xff\xff\xff\xffA\x01\x02\x03\x04") }), ""},
		"source, cut":          {Source, udp(t, func([]byte) []byte { return sourceInfo(1, 16, 0)[:20] }), ""},
		"source, short":        {Source, udp(t, func([]byte) []byte { return []byte("\xff\xff\xff\xff") }), ""},
		"bedrock":              {Bedrock, udp(t, bedrock(`MCPE;My\;server;748;1.21.40;7;30;123;World;Survival;1;19132;19133;`)), "{7 30}"},
		"bedrock, plain name":  {Bedrock, udp(t, bedrock(`MCPE;Essai; 5;Cairn;1009;1.26.60;0;25;123;World;`)), "{0 25}"},
		"bedrock, cut":         {Bedrock, udp(t, bedrock(`MCPE;x`)), ""},
		"fivem":                {FiveM, fivem(t, 200, `{"clients":31,"gametype":"RP","hostname":"x","sv_maxclients":"48"}`), "{31 48}"},
		"fivem, number":        {FiveM, fivem(t, 200, `{"clients":0,"sv_maxclients":48}`), "{0 48}"},
		"fivem, a website":     {FiveM, fivem(t, 200, `{"hello":1}`), ""},
		"fivem, elsewhere":     {FiveM, fivem(t, 302, ""), ""},
	} {
		t.Run(name, func(t *testing.T) {
			a, err := ask(t.Context(), c.p, c.addr)
			if c.want == "" {
				if err == nil {
					t.Errorf("accepted: %+v", a)
				}
			} else if err != nil || fmt.Sprint(a) != c.want {
				t.Errorf("%+v, %v; want %s", a, err, c.want)
			}
		})
	}
	if n := challenged.Load(); n != 1 {
		t.Errorf("challenged %d times", n)
	}
}

func TestAllowed(t *testing.T) {
	for addr, want := range map[string]bool{
		"203.0.113.4:25565": true, "10.0.0.4:25565": true, "[2001:db8::1]:25565": true,
		"127.0.0.1:27017": false, "[::1]:80": false, "[::ffff:127.0.0.1]:80": false, "0.0.0.0:80": false, "169.254.169.254:80": false,
		"[fe80::1]:80": false, "224.0.0.1:80": false, "255.255.255.255:80": false, "203.0.113.4:0": false,
	} {
		if got := Allowed(netip.MustParseAddrPort(addr)); got != want {
			t.Errorf("%s: %t", addr, got)
		}
	}
	if _, err := Ask(t.Context(), Minecraft, netip.MustParseAddrPort("127.0.0.1:1")); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Errorf("asked its own machine: %v", err)
	}
}

func TestOpen(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := Open(t.Context(), netip.MustParseAddrPort(l.Addr().String())); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Errorf("the machine of Cairn: %v", err)
	}
}
