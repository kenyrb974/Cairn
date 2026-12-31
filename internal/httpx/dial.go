package httpx

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"syscall"
	"time"
)

// ErrForbiddenAddress: the name leads to an address no source lives on.
var ErrForbiddenAddress = errors.New("this address is not allowed: link-local, multicast or unspecified")

// Dialer refuses the addresses where cloud providers serve their machines'
// credentials (169.254.169.254, fd00:ec2::254), and those that are no
// single host. Private and local addresses stay open: panels and Proxmox
// live there. The check is made on the address really dialled, after DNS.
func Dialer(timeout time.Duration) *net.Dialer {
	return dialer(timeout, Forbidden, ErrForbiddenAddress)
}

func dialer(timeout time.Duration, refused func(netip.Addr) bool, reason error) *net.Dialer {
	return &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return err
		}
		if refused(ap.Addr()) {
			return reason
		}
		return nil
	}}
}

// ErrNotPublic: the name leads to an address outside the public Internet.
var ErrNotPublic = errors.New("this address is not on the public Internet")

// PublicDialer only reaches the public Internet. It is for the names that
// nobody chose in Cairn (DNS records, answers of a registry): they must not
// make it knock on the doors of the local network.
func PublicDialer(timeout time.Duration) *net.Dialer {
	return dialer(timeout, func(a netip.Addr) bool { return !Public(a) }, ErrNotPublic)
}

// notPublic are the special ranges the methods of netip.Addr do not know.
// The last ones carry an IPv4 address that may be a private one.
var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("::/96"), netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001::/32"), netip.MustParsePrefix("2002::/16"),
}

// Public tells whether an address is on the public Internet.
func Public(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	return a.IsGlobalUnicast() && !a.IsPrivate() && !slices.ContainsFunc(notPublic, func(p netip.Prefix) bool { return p.Contains(a) })
}

var metadataV6 = netip.MustParseAddr("fd00:ec2::254")

// Forbidden tells whether Dialer refuses an address, for the libraries that
// open their own connections.
func Forbidden(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	return a.IsLinkLocalUnicast() || a.IsMulticast() || a.IsUnspecified() || a == metadataV6 || a == netip.AddrFrom4([4]byte{255, 255, 255, 255})
}

// connectTimeout is enough for a slow line, and short enough not to make
// everything wait for a machine that is off.
const connectTimeout = 10 * time.Second

// Transport is http.DefaultTransport with Dialer.
func Transport() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = Dialer(connectTimeout).DialContext
	return tr
}

var sharedTransport = Transport()
