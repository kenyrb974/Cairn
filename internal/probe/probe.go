// Package probe looks at addresses the way a customer does: a web page, a
// port, a DNS name. An administrator chooses each of them.
package probe

import (
	"context"
	"errors"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/kenyrb974/cairn/internal/status"
)

const (
	KindHTTP = "http"
	KindTCP  = "tcp"
	KindDNS  = "dns"
)

// Records are the DNS records that can be asked for.
var Records = []string{"A", "AAAA", "MX", "TXT", "NS"}

const (
	MaxChecks = 200
	maxText   = 300
	MaxSlow   = 9000 // ms, under the time a check may take
)

// Check is one address to look at.
type Check struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Target string `json:"target"` // URL, host:port, or DNS name

	Status   int    `json:"status,omitempty"`   // HTTP: the only code accepted; 0: any success
	Contains string `json:"contains,omitempty"` // HTTP: text the page must hold
	Record   string `json:"record,omitempty"`   // DNS
	Answer   string `json:"answer,omitempty"`   // DNS: one of the answers; "": any
	Resolver string `json:"resolver,omitempty"` // DNS: address of the server to ask; "": the machine's own

	SlowMS int `json:"slow_ms,omitempty"` // slower is a disturbance; 0: never
}

// The errors below are shown as they are in the console, in French.
var (
	ErrName     = errors.New("Donne un nom, de 80 caractères au plus.")
	ErrKind     = errors.New("Choisis ce qu'il faut vérifier : une page web, un port ou un nom DNS.")
	ErrURL      = errors.New("Écris une adresse complète, par exemple https://panel.exemple.fr. Pas de mot de passe dedans.")
	ErrHostPort = errors.New("Écris un nom ou une adresse IP puis un port, par exemple jeu.exemple.fr:25565.")
	ErrDNSName  = errors.New("Écris un nom de domaine, par exemple exemple.fr.")
	ErrStatus   = errors.New("Le code HTTP attendu va de 100 à 599.")
	ErrText     = errors.New("Le texte attendu tient sur une ligne, de 300 caractères au plus.")
	ErrResolver = errors.New("Le serveur DNS à interroger s'écrit avec son adresse IP, par exemple 1.1.1.1.")
	ErrSlow     = errors.New("La lenteur va de 1 à 9000 millisecondes. Laisse vide pour ne pas la surveiller.")
)

func validHost(h string) bool {
	if _, err := netip.ParseAddr(h); err == nil {
		return true
	}
	return validName(h)
}

func validName(h string) bool {
	h = strings.TrimSuffix(h, ".")
	if h == "" || len(h) > 253 {
		return false
	}
	for part := range strings.SplitSeq(h, ".") {
		if part == "" || len(part) > 63 || strings.ContainsFunc(part, func(r rune) bool {
			return r != '-' && r != '_' && (r > unicode.MaxASCII || !unicode.IsLetter(r) && !unicode.IsDigit(r))
		}) {
			return false
		}
	}
	return true
}

func validText(s string) bool {
	return len(s) <= maxText && !strings.ContainsFunc(s, unicode.IsControl)
}

// SplitTarget separates the host of a TCP target from its port.
func SplitTarget(t string) (host string, port int, ok bool) {
	i := strings.LastIndex(t, ":")
	if i < 0 {
		return "", 0, false
	}
	host = t[:i]
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	} else if strings.Contains(host, ":") {
		return "", 0, false // IPv6 goes between brackets
	}
	port, err := strconv.Atoi(t[i+1:])
	return host, port, err == nil && port > 0 && port < 65536 && validHost(host)
}

// Clean drops what does not concern the kind of the check, and returns the
// first problem.
func (c *Check) Clean() error {
	c.Name, c.Target = strings.TrimSpace(c.Name), strings.TrimSpace(c.Target)
	c.Contains, c.Answer, c.Resolver = strings.TrimSpace(c.Contains), strings.TrimSpace(c.Answer), strings.TrimSpace(c.Resolver)
	if c.Kind != KindHTTP {
		c.Status, c.Contains = 0, ""
	}
	if c.Kind != KindDNS {
		c.Record, c.Answer, c.Resolver = "", "", ""
	}
	if c.Name == "" || len([]rune(c.Name)) > 80 || !validText(c.Name) {
		return ErrName
	}
	switch c.Kind {
	case KindHTTP:
		u, err := url.Parse(c.Target)
		if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || !validHost(u.Hostname()) || len(c.Target) > 1000 {
			return ErrURL
		}
		if c.Status != 0 && (c.Status < 100 || c.Status > 599) {
			return ErrStatus
		}
	case KindTCP:
		if _, _, ok := SplitTarget(c.Target); !ok {
			return ErrHostPort
		}
	case KindDNS:
		if !validName(c.Target) {
			return ErrDNSName
		}
		if !slices.Contains(Records, c.Record) {
			c.Record = Records[0]
		}
		if c.Resolver != "" {
			if _, err := netip.ParseAddr(c.Resolver); err != nil {
				return ErrResolver
			}
		}
	default:
		return ErrKind
	}
	if !validText(c.Contains) || !validText(c.Answer) {
		return ErrText
	}
	if c.SlowMS < 0 || c.SlowMS > MaxSlow {
		return ErrSlow
	}
	return nil
}

// Why a check failed.
const (
	ReasonDNS      = "dns"     // the name leads nowhere
	ReasonRefused  = "refused" // nothing listens there
	ReasonTimeout  = "timeout"
	ReasonTLS      = "tls"
	ReasonStatus   = "status"
	ReasonContent  = "content"
	ReasonAnswer   = "answer"
	ReasonAddress  = "address" // one that Cairn never contacts
	ReasonRedirect = "redirect"
	ReasonOther    = "other"
	ReasonOffline  = "offline" // Cairn itself has no network
)

// Reading is the result of one look.
type Reading struct {
	OK     bool
	Took   time.Duration
	Reason string // when not OK
	Code   int    // HTTP
}

// Prober looks once. Net is the real one.
type Prober interface {
	Probe(ctx context.Context, c Check) Reading
	// Online tells whether Cairn's machine reaches the Internet.
	Online(ctx context.Context) bool
	// Outside tells whether a check goes through the Internet.
	Outside(ctx context.Context, c Check) bool
}

// Result is what is known of a check.
type Result struct {
	Reading
	State  status.State // after the confirmation
	At     time.Time    // last look
	Since  time.Time    // start of State, as far as this start of Cairn knows
	failed int          // in a row
}

// confirm is how many looks must fail before it is an outage: one lost
// packet is not.
const confirm = 2

// Next gives the result that follows r.
func (r Result) Next(c Check, got Reading, now time.Time) Result {
	n := Result{Reading: got, State: r.State, At: now, Since: r.Since, failed: r.failed}
	if n.State == "" {
		n.State = status.Unknown
	}
	switch {
	case got.Reason == ReasonOffline:
		n.State = status.Unknown
	case !got.OK:
		n.failed++
		if n.failed >= confirm {
			n.State = status.Down
		}
	case c.SlowMS > 0 && got.Took > time.Duration(c.SlowMS)*time.Millisecond:
		n.failed, n.State = 0, status.Degraded
	default:
		n.failed, n.State = 0, status.Operational
	}
	if n.State != r.State || r.Since.IsZero() {
		n.Since = now
	}
	return n
}
