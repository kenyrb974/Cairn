package settings

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/textproto"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/adapters/cloudflare"
	"github.com/kenyrb974/cairn/adapters/pufferpanel"
	"github.com/kenyrb974/cairn/adapters/s3"
	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/gear"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// What a test may answer. A refused connection and one that never answers
// get the same words, and nothing of what the address returned is shown:
// the test says whether a source works, it does not explore a network.
var (
	errDenied      = UserError("L'adresse répond mais refuse la connexion : vérifie le jeton, ou l'identifiant et le mot de passe, et ses droits de lecture.")
	errNotFound    = UserError("L'adresse répond, mais pas comme ce type de système : vérifie l'adresse et le type choisi.")
	errRegion      = UserError("Le bucket est dans une autre région : recopie celle que donne ton fournisseur dans « Région ».")
	errDown        = UserError("L'adresse répond par une erreur interne : le système est peut-être en panne ou en maintenance.")
	errMoved       = UserError("L'adresse renvoie vers une autre : écris l'adresse finale.")
	errNoAnswer    = UserError("Aucune réponse à cette adresse et ce port : vérifie-les, et que Cairn a le droit d'y accéder (pare-feu).")
	errSilent      = UserError("Aucun appareil ne répond. Vérifie les adresses et le pare-feu, et que le protocole est activé dessus. En SNMP, une mauvaise communauté ne reçoit pas de réponse non plus.")
	errDNS         = UserError("Ce nom de domaine n'existe pas ou n'est pas trouvé depuis la machine de Cairn.")
	errCert        = UserError("Le certificat de cette adresse n'est pas reconnu : colle le certificat de ton autorité dans « Certificat », ou corrige l'adresse.")
	errForbidden   = UserError("Cette adresse est interdite : aucun système ne s'y trouve.")
	errOther       = UserError("La lecture a échoué. Le détail est dans le journal du serveur cairn web.")
	errSlow        = UserError("La lecture n'a pas fini à temps : l'adresse est peut-être bonne, mais lente.")
	errPowerDenied = UserError("La lecture marche, mais le panel refuse la clé client : recopie-la en entier, et vérifie que ce n'est pas la clé Application.")
	errPowerAdmin  = UserError("La lecture marche, mais la clé client n'est pas celle d'un administrateur du panel : elle ne pourrait pas redémarrer les serveurs des clients.")
	errPufferAdmin = UserError("PufferPanel accepte ce client OAuth2, mais son compte n'est pas administrateur : il ne verrait que ses propres serveurs. Crée-le depuis un compte administrateur.")
	errBusyAPI     = UserError("L'adresse demande de ralentir : trop de demandes. Réessaie dans quelques minutes.")
)

// Explain turns a technical error into one of the sentences above.
func Explain(err error) error {
	var status *httpx.StatusError
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var unknownCA x509.UnknownAuthorityError
	var host x509.HostnameError
	var netErr net.Error
	var op *net.OpError
	var syntax *json.SyntaxError
	var typ *json.UnmarshalTypeError
	var proto *textproto.Error
	var unknown *gear.CertError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrUnreadable):
		return ErrUnreadable
	case errors.Is(err, httpx.ErrForbiddenAddress):
		return errForbidden
	case errors.Is(err, s3.ErrRegion):
		return errRegion
	case errors.As(err, &unknown):
		return UserError(strings.ToUpper(unknown.Error()[:1]) + unknown.Error()[1:])
	case errors.Is(err, gear.ErrDenied):
		return errDenied
	case errors.Is(err, gear.ErrSilent):
		return errSilent
	case errors.As(err, &status):
		switch {
		case status.Code == 401 || status.Code == 403:
			return errDenied
		case status.Code == 429:
			return errBusyAPI
		case status.Code >= 500:
			return errDown
		case status.Code >= 300 && status.Code < 400:
			return errMoved
		}
		return errNotFound
	case errors.As(err, &proto): // SMTP
		if proto.Code == 535 || proto.Code == 534 || proto.Code == 530 {
			return errDenied
		}
		return errOther
	case errors.Is(err, cloudflare.ErrToken), errors.Is(err, cloudflare.ErrDNS), errors.Is(err, cloudflare.ErrNoZone):
		return errDenied
	case errors.Is(err, pufferpanel.ErrAdmin):
		return errPufferAdmin
	case errors.As(err, &cert), errors.As(err, &unknownCA), errors.As(err, &host):
		return errCert
	case errors.As(err, &dns):
		return errDNS
	case errors.As(err, &syntax), errors.As(err, &typ):
		return errNotFound
	case errors.As(err, &op):
		return errNoAnswer
	case errors.Is(err, context.DeadlineExceeded):
		return errSlow
	case errors.As(err, &netErr):
		return errNoAnswer
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return errNotFound
	}
	return errOther
}

// ReadSource reads a source once, saving nothing. The first error is the
// one to show, the second goes to the server's log.
func (m *Manager) ReadSource(ctx context.Context, src config.Source) (core.SourceStats, []string, error, error) {
	c, err := m.Build(src)
	if err != nil {
		return core.SourceStats{}, nil, errOther, err
	}
	var raw error
	inv := core.Collect(ctx, []core.Collector{spy{c, &raw}}, nil, m.now)
	if raw != nil {
		return core.SourceStats{}, nil, Explain(raw), raw
	}
	if p, ok := c.(core.PowerChecker); ok && src.ClientToken != "" {
		if err := p.CheckPower(ctx); err != nil {
			return core.SourceStats{}, nil, explainPower(err), err
		}
	}
	var notes []string
	for _, w := range inv.Warnings {
		notes = append(notes, w.Err)
	}
	return core.ComputeStats(inv).Sources[0], notes, nil, nil
}

// explainPower is about the second key only: the first one just worked.
func explainPower(err error) error {
	if errors.Is(err, core.ErrPowerKey) {
		return errPowerAdmin
	}
	if e := Explain(err); e != errDenied {
		return e
	}
	return errPowerDenied
}

type spy struct {
	core.Collector
	err *error
}

func (s spy) Collect(ctx context.Context) (*core.Partial, error) {
	p, err := s.Collector.Collect(ctx)
	*s.err = err
	return p, err
}

// Explained is a source of the console: its errors are shown to every
// account that opens the systems page, so they say no more than a test.
func Explained(c core.Collector, logf func(string, ...any)) core.Collector {
	return explained{c, logf}
}

type explained struct {
	core.Collector
	logf func(string, ...any)
}

func (e explained) Collect(ctx context.Context) (*core.Partial, error) {
	p, err := e.Collector.Collect(ctx)
	if err != nil {
		if e.logf != nil {
			e.logf("source %s : %v", e.Name(), err)
		}
		return p, shown{Explain(err), err}
	}
	return p, nil
}

// MaxAge keeps a backup source a backup source; the others have none.
func (e explained) MaxAge() time.Duration {
	if b, ok := e.Collector.(core.BackupSource); ok {
		return b.MaxAge()
	}
	return 0
}

// shown prints the explanation and keeps the cause for errors.As.
type shown struct{ text, cause error }

func (s shown) Error() string { return s.text.Error() }
func (s shown) Unwrap() error { return s.cause }

// Broken stands for a source that cannot be built, so that it shows.
func Broken(name, typ string, err error) core.Collector { return broken{name, typ, err} }

type broken struct {
	name, typ string
	err       error
}

func (b broken) Name() string                                   { return b.name }
func (b broken) System() string                                 { return b.typ }
func (b broken) Kind() core.Kind                                { return KindOf(b.typ) }
func (b broken) Collect(context.Context) (*core.Partial, error) { return nil, b.err }

// KindOf is the area of a source type.
func KindOf(typ string) core.Kind {
	switch typ {
	case "clientxcms", "whmcs", "paymenter", "fossbilling":
		return core.KindBilling
	case "pterodactyl", "pelican", "pufferpanel":
		return core.KindPanel
	case "proxmox":
		return core.KindHypervisor
	case "cloudflare", "ovh", "powerdns":
		return core.KindNetwork
	case "discord":
		return core.KindSupport
	case "loki":
		return core.KindLogs
	case "prometheus", "redfish", "ipmi", "snmp":
		return core.KindMetrics
	}
	return core.KindBackup
}
