// Package gamequery asks a game server how many players are on it, the way
// the server lists of the games do: without an account, and changing nothing.
//
// The answers come from the servers of customers: they are bounded, and only
// two numbers are kept from them, never the name of a player.
package gamequery

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// Answer is what a server says of itself.
type Answer struct {
	Players int
	Max     int // 0: not said
}

// Protocol is a way to ask.
type Protocol string

const (
	Minecraft Protocol = "minecraft" // Java Edition, 1.7 and later
	Source    Protocol = "source"    // Steam: Counter-Strike, Garry's Mod, Rust, ARK, Valheim…
	Bedrock   Protocol = "bedrock"   // Minecraft Bedrock Edition
	FiveM     Protocol = "fivem"     // FiveM and RedM
)

// Protocols are in the order of preference when a server answers to several.
var Protocols = []Protocol{Minecraft, FiveM, Source, Bedrock}

// Timeout is how long a server may take to answer.
const Timeout = 3 * time.Second

// maxAnswer holds a Minecraft status with its icon, and not much more.
const maxAnswer = 512 << 10

// maxPlayers: above, the server says anything.
const maxPlayers = 100_000

var errAnswer = errors.New("answer not understood")

// Allowed refuses the addresses that lead back to the machine of Cairn, or to
// no single machine. Private ones are fine: hosters often use them.
func Allowed(a netip.AddrPort) bool {
	ip := a.Addr().Unmap()
	return a.IsValid() && a.Port() > 0 && !ip.IsLoopback() && !ip.IsUnspecified() && !ip.IsMulticast() && !ip.IsLinkLocalUnicast() &&
		ip != netip.AddrFrom4([4]byte{255, 255, 255, 255})
}

// Ask asks once, in one way.
func Ask(ctx context.Context, p Protocol, addr netip.AddrPort) (Answer, error) {
	if !Allowed(addr) {
		return Answer{}, fmt.Errorf("address not allowed: %s", addr)
	}
	return ask(ctx, p, addr)
}

// Open reports whether a TCP connection opens, and closes it at once.
func Open(ctx context.Context, addr netip.AddrPort) error {
	if !Allowed(addr) {
		return fmt.Errorf("address not allowed: %s", addr)
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	c, err := dial(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	return c.Close()
}

func ask(ctx context.Context, p Protocol, addr netip.AddrPort) (a Answer, err error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	switch p {
	case Minecraft:
		a, err = askMinecraft(ctx, addr)
	case Source:
		a, err = askSource(ctx, addr)
	case Bedrock:
		a, err = askBedrock(ctx, addr)
	case FiveM:
		a, err = askFiveM(ctx, addr)
	default:
		return a, fmt.Errorf("unknown protocol %q", p)
	}
	if err != nil {
		return Answer{}, err
	}
	if a.Players < 0 || a.Players > maxPlayers {
		return Answer{}, errAnswer
	}
	if a.Max < 0 || a.Max > maxPlayers {
		a.Max = 0
	}
	return a, nil
}

func dial(ctx context.Context, network string, addr netip.AddrPort) (net.Conn, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, network, addr.String())
	if err != nil {
		return nil, err
	}
	if t, ok := ctx.Deadline(); ok {
		if err := c.SetDeadline(t); err != nil {
			c.Close()
			return nil, err
		}
	}
	return c, nil
}

// --- Minecraft Java -------------------------------------------------------------

func askMinecraft(ctx context.Context, addr netip.AddrPort) (Answer, error) {
	c, err := dial(ctx, "tcp", addr)
	if err != nil {
		return Answer{}, err
	}
	defer c.Close()
	host := addr.Addr().String()
	// A handshake: version -1, which only asks, then the address.
	hello := []byte{0x00, 0xff, 0xff, 0xff, 0xff, 0x0f}
	hello = binary.AppendUvarint(hello, uint64(len(host)))
	hello = append(hello, host...)
	hello = binary.BigEndian.AppendUint16(hello, addr.Port())
	hello = append(hello, 0x01) // next: status
	out := append(binary.AppendUvarint(nil, uint64(len(hello))), hello...)
	if _, err := c.Write(append(out, 0x01, 0x00)); err != nil { // status request
		return Answer{}, err
	}
	r := bufio.NewReader(io.LimitReader(c, maxAnswer))
	if _, err := binary.ReadUvarint(r); err != nil { // length of the packet
		return Answer{}, err
	}
	if id, err := binary.ReadUvarint(r); err != nil || id != 0 {
		return Answer{}, errors.Join(errAnswer, err)
	}
	n, err := binary.ReadUvarint(r)
	if err != nil || n > maxAnswer {
		return Answer{}, errors.Join(errAnswer, err)
	}
	var s struct {
		Players *struct {
			Online int `json:"online"`
			Max    int `json:"max"`
		} `json:"players"`
	}
	if err := json.NewDecoder(io.LimitReader(r, int64(n))).Decode(&s); err != nil {
		return Answer{}, err
	}
	if s.Players == nil { // starting, or hidden by its owner
		return Answer{}, errAnswer
	}
	return Answer{s.Players.Online, s.Players.Max}, nil
}

// --- Source -------------------------------------------------------------------------

func askSource(ctx context.Context, addr netip.AddrPort) (Answer, error) {
	c, err := dial(ctx, "udp", addr)
	if err != nil {
		return Answer{}, err
	}
	defer c.Close()
	ask := []byte("\xff\xff\xff\xffTSource Engine Query\x00")
	send, buf := ask, make([]byte, 4096)
	for range 3 { // some answer with another challenge first
		if _, err := c.Write(send); err != nil {
			return Answer{}, err
		}
		n, err := c.Read(buf)
		if err != nil {
			return Answer{}, err
		}
		b, ok := bytes.CutPrefix(buf[:n], []byte("\xff\xff\xff\xff"))
		if !ok || len(b) < 2 {
			return Answer{}, errAnswer
		}
		switch b[0] {
		case 'A':
			if len(b) < 5 {
				return Answer{}, errAnswer
			}
			send = append(bytes.Clone(ask), b[1:5]...)
		case 'I':
			b = b[2:]     // protocol version
			for range 4 { // name, map, folder, game
				_, after, ok := bytes.Cut(b, []byte{0})
				if !ok {
					return Answer{}, errAnswer
				}
				b = after
			}
			if len(b) < 5 {
				return Answer{}, errAnswer
			}
			// Two bytes of game number, then players, places and bots.
			// Bots are counted among the players.
			return Answer{max(int(b[2])-int(b[4]), 0), int(b[3])}, nil
		default:
			return Answer{}, errAnswer
		}
	}
	return Answer{}, errAnswer
}

// --- Minecraft Bedrock ----------------------------------------------------------------

var rakMagic = []byte{0x00, 0xff, 0xff, 0x00, 0xfe, 0xfe, 0xfe, 0xfe, 0xfd, 0xfd, 0xfd, 0xfd, 0x12, 0x34, 0x56, 0x78}

func askBedrock(ctx context.Context, addr netip.AddrPort) (Answer, error) {
	c, err := dial(ctx, "udp", addr)
	if err != nil {
		return Answer{}, err
	}
	defer c.Close()
	ping := binary.BigEndian.AppendUint64([]byte{0x01}, uint64(time.Now().UnixMilli()))
	ping = append(ping, rakMagic...)
	ping = binary.BigEndian.AppendUint64(ping, rand.Uint64())
	if _, err := c.Write(ping); err != nil {
		return Answer{}, err
	}
	buf := make([]byte, 4096)
	n, err := c.Read(buf)
	if err != nil {
		return Answer{}, err
	}
	// Kind, time, server number, magic, length of the text, text.
	const head = 1 + 8 + 8 + 16 + 2
	b := buf[:n]
	if n < head || b[0] != 0x1c || !bytes.Equal(b[17:33], rakMagic) {
		return Answer{}, errAnswer
	}
	// Edition;name;protocol;version;players;places;… The name may hold ";",
	// written "\;" or not: the version tells where it ends.
	f := strings.Split(string(b[head:]), ";")
	for i := 2; i+3 < len(f); i++ {
		_, err := strconv.Atoi(f[i])
		players, err1 := strconv.Atoi(f[i+2])
		places, err2 := strconv.Atoi(f[i+3])
		if errors.Join(err, err1, err2) == nil && strings.Contains(f[i+1], ".") {
			return Answer{players, places}, nil
		}
	}
	return Answer{}, errAnswer
}

// --- FiveM ------------------------------------------------------------------------------

func askFiveM(ctx context.Context, addr netip.AddrPort) (Answer, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr.String()+"/dynamic.json", nil)
	if err != nil {
		return Answer{}, err
	}
	// No proxy, no redirection: only this address is asked.
	hc := http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := hc.Do(req)
	if err != nil {
		return Answer{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Answer{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var s struct {
		Clients *int `json:"clients"`
		Max     any  `json:"sv_maxclients"` // text, or a number in some versions
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAnswer)).Decode(&s); err != nil {
		return Answer{}, err
	}
	if s.Clients == nil {
		return Answer{}, errAnswer
	}
	places, _ := strconv.Atoi(fmt.Sprint(s.Max))
	return Answer{*s.Clients, places}, nil
}
