// Package gear reads the hardware itself rather than the system on it:
// management controllers, UPS, power strips and switches. A source lists many
// of them, which share an account. The protocols are in adapters/redfish,
// adapters/ipmi and adapters/snmp.
package gear

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// Limits. All the devices must fit in the time a source has (core.Meter).
const (
	MaxDevices = 60
	atOnce     = 20
	timeout    = 30 * time.Second // for one
)

// Device is one line of the list.
type Device struct {
	Host    string // name or address, with a port when it is not the usual one
	Machine string // the name Cairn knows it by, when it was given
	Pin     string // SHA-256 of its certificate, in hexadecimal
}

const pinPrefix = "sha256:"

// Parse reads the list: an address per line, then the name of the machine
// and the fingerprint of its certificate, both optional.
func Parse(text string) ([]Device, error) {
	var out []Device
	seen := map[string]bool{}
	for line := range strings.Lines(text) {
		words := strings.Fields(line)
		if len(words) == 0 {
			continue
		}
		d := Device{Host: strings.ToLower(words[0])}
		if err := checkHost(d.Host); err != nil {
			return nil, err
		}
		var name []string
		for _, w := range words[1:] {
			if p, ok := strings.CutPrefix(strings.ToLower(w), pinPrefix); ok {
				p = strings.ReplaceAll(p, ":", "")
				if raw, err := hex.DecodeString(p); err != nil || len(raw) != sha256.Size {
					return nil, fmt.Errorf("%q: not the SHA-256 fingerprint of a certificate", w)
				}
				d.Pin = p
				continue
			}
			name = append(name, w)
		}
		if d.Machine = strings.Join(name, " "); len(d.Machine) > 100 {
			return nil, fmt.Errorf("%q: name too long", d.Machine)
		}
		if seen[d.Host] {
			return nil, fmt.Errorf("%q: listed twice", d.Host)
		}
		seen[d.Host] = true
		out = append(out, d)
	}
	if len(out) == 0 || len(out) > MaxDevices {
		return nil, fmt.Errorf("%d devices, between 1 and %d are possible", len(out), MaxDevices)
	}
	return out, nil
}

func checkHost(s string) error {
	bad := fmt.Errorf("%q: not the address of a device", s)
	host := s
	if _, err := netip.ParseAddr(s); err != nil {
		if h, port, err := net.SplitHostPort(s); err == nil {
			if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
				return bad
			}
			host = h
		}
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return nil
	}
	if host == "" || len(host) > 253 || strings.HasPrefix(host, "-") ||
		strings.ContainsFunc(host, func(r rune) bool {
			return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '.' && r != '_'
		}) {
		return bad
	}
	return nil
}

// Address gives the host and the port of the device.
func (d Device) Address(port int) (string, int) {
	if _, err := netip.ParseAddr(d.Host); err != nil {
		if h, p, err := net.SplitHostPort(d.Host); err == nil {
			n, _ := strconv.Atoi(p) // checked by Parse
			return h, n
		}
	}
	return d.Host, port
}

// Lookup resolves the device, and refuses the addresses httpx does.
func (d Device) Lookup(ctx context.Context, port int) (netip.AddrPort, error) {
	host, port := d.Address(port)
	list, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return netip.AddrPort{}, err
	}
	for _, a := range list {
		if httpx.Forbidden(a) {
			return netip.AddrPort{}, httpx.ErrForbiddenAddress
		}
	}
	return netip.AddrPortFrom(list[0].Unmap(), uint16(port)), nil
}

// What the protocols say the same way.
var (
	ErrDenied = errors.New("the device refuses the account")
	ErrSilent = errors.New("no answer")
)

// Fingerprint names a certificate, for Device.Pin.
func Fingerprint(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// CertError is a certificate that nothing vouches for. These devices make
// their own, so the person is asked to recognise it once.
type CertError struct{ Print string }

func (e *CertError) Error() string {
	return "certificat inconnu. Si c'est bien celui de cet appareil, ajoute au bout de sa ligne : " + pinPrefix + e.Print
}

// Reader asks one device. The answer needs no reference; note says what the
// device refused to give, "" when nothing.
type Reader func(ctx context.Context, d Device) (u core.Usage, note string, err error)

// Source is a list of devices read the same way.
type Source struct {
	name, system string
	devices      []Device
	read         Reader
}

var _ core.Meter = (*Source)(nil)

func New(name, system, list string, read Reader) (*Source, error) {
	devices, err := Parse(list)
	if err != nil {
		return nil, fmt.Errorf("%s %q: %w", system, name, err)
	}
	return &Source{name, system, devices, read}, nil
}

func (s *Source) Name() string    { return s.name }
func (s *Source) System() string  { return s.system }
func (s *Source) Kind() core.Kind { return core.KindMetrics }

// Collect only checks that the devices answer: the inventory does not change
// with them.
func (s *Source) Collect(ctx context.Context) (*core.Partial, error) {
	_, notes, failed := s.readAll(ctx)
	if len(failed) == len(s.devices) {
		return nil, failed[0].err
	}
	p := &core.Partial{Warnings: notes}
	for _, f := range failed {
		p.Warnings = append(p.Warnings, f.d.Host+" : "+why(f.err))
	}
	return p, nil
}

// Usage leaves out the devices that do not answer: their measures stop, and
// the page says so.
func (s *Source) Usage(ctx context.Context) ([]core.Usage, error) {
	list, _, failed := s.readAll(ctx)
	if len(failed) == len(s.devices) {
		return nil, failed[0].err
	}
	return list, nil
}

type failure struct {
	d   Device
	err error
}

func (s *Source) readAll(ctx context.Context) (list []core.Usage, notes []string, failed []failure) {
	answers, said, errs := make([]core.Usage, len(s.devices)), make([]string, len(s.devices)), make([]error, len(s.devices))
	slots := make(chan struct{}, atOnce)
	var wg sync.WaitGroup
	for i, d := range s.devices {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			defer func() {
				if v := recover(); v != nil { // an answer no library expected
					errs[i] = fmt.Errorf("%v", v)
				}
			}()
			c, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			answers[i], said[i], errs[i] = s.read(c, d)
		})
	}
	wg.Wait()
	for i, d := range s.devices {
		if errs[i] != nil {
			failed = append(failed, failure{d, fmt.Errorf("%s: %w", d.Host, errs[i])})
			continue
		}
		if said[i] != "" {
			notes = append(notes, d.Host+" : "+said[i])
		}
		u := answers[i]
		host, _ := d.Address(0)
		u.Ref = core.SourceRef{System: s.system, Instance: s.name, ID: d.Host}
		u.Kind = cmp.Or(u.Kind, core.UsageNode)
		u.Aliases = []string{u.Name, host}
		if d.Machine != "" { // a person knows better
			u.Name, u.Aliases = d.Machine, []string{d.Machine}
		}
		u.Name = cmp.Or(u.Name, d.Host)
		slices.SortFunc(u.Faults, func(a, b core.Fault) int { return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Part, b.Part)) })
		u.Faults = slices.Compact(u.Faults)
		list = append(list, u)
	}
	return list, notes, failed
}

// why is shown to the accounts that open the systems page.
func why(err error) string {
	var cert *CertError
	var unknown *tls.CertificateVerificationError
	var dns *net.DNSError
	switch {
	case errors.As(err, &cert):
		return cert.Error()
	case errors.As(err, &unknown):
		return "certificat refusé"
	case errors.Is(err, ErrDenied):
		return "refuse le compte ou le mot de passe"
	case errors.Is(err, httpx.ErrForbiddenAddress):
		return "adresse interdite"
	case errors.As(err, &dns):
		return "nom introuvable"
	case errors.Is(err, ErrSilent), errors.Is(err, context.DeadlineExceeded):
		return "aucune réponse"
	}
	return "lecture impossible"
}
