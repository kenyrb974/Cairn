package httpx

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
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
	return &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return err
		}
		if forbidden(ap.Addr()) {
			return ErrForbiddenAddress
		}
		return nil
	}}
}

var metadataV6 = netip.MustParseAddr("fd00:ec2::254")

func forbidden(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	return a.IsLinkLocalUnicast() || a.IsMulticast() || a.IsUnspecified() || a == metadataV6 || a == netip.AddrFrom4([4]byte{255, 255, 255, 255})
}

// Transport is http.DefaultTransport with Dialer.
func Transport() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = Dialer(30 * time.Second).DialContext
	return tr
}

var sharedTransport = Transport()
