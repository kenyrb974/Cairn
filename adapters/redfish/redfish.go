// Package redfish reads management controllers over HTTPS: iLO 4 and later,
// iDRAC, XClarity, the BMC of Supermicro and the others that follow the
// Redfish standard of the DMTF. Read-only: GET requests.
package redfish

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/gear"
	"github.com/kenyrb974/cairn/internal/httpx"
)

const (
	maxChassis  = 8       // one server also shows its disk bays
	maxSupplies = 8       // of one chassis
	maxAnswer   = 4 << 20 // bytes
)

type Options struct {
	Name, Hosts    string // Hosts: see gear.Parse
	User, Password string
	CA             string // a path or a PEM
}

func New(o Options) (*gear.Source, error) {
	r := &reader{auth: "Basic " + base64.StdEncoding.EncodeToString([]byte(o.User+":"+o.Password)), clients: map[string]*http.Client{}}
	if o.CA != "" { // also checks it
		c := httpx.New(nil)
		if err := c.WithCAFile(o.CA); err != nil {
			return nil, fmt.Errorf("redfish %q: %w", o.Name, err)
		}
		r.roots = c.HTTP.Transport.(*http.Transport).TLSClientConfig.RootCAs
	}
	return gear.New(o.Name, "redfish", o.Hosts, r.read)
}

type reader struct {
	auth  string
	roots *x509.CertPool

	mu      sync.Mutex
	clients map[string]*http.Client // by device
}

// client keeps one connection per device: these controllers take a second to
// open one. A pinned certificate replaces the authorities, never the check.
func (r *reader) client(d gear.Device) *http.Client {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c := r.clients[d.Host]; c != nil {
		return c
	}
	conf := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: r.roots}
	if d.Pin != "" {
		conf.InsecureSkipVerify = true
		conf.VerifyConnection = func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("no certificate")
			}
			if p := gear.Fingerprint(cs.PeerCertificates[0].Raw); p != d.Pin {
				return &gear.CertError{Print: p}
			}
			return nil
		}
	}
	tr := httpx.Transport()
	tr.Proxy, tr.TLSClientConfig, tr.MaxConnsPerHost = nil, conf, 2
	c := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r.clients[d.Host] = c
	return c
}

type link struct {
	ID string `json:"@odata.id"`
}

// under gives a page below this one. HPE ends its addresses with a slash.
func (l link) under(page string) string { return strings.TrimSuffix(l.ID, "/") + "/" + page }

type state struct {
	State  string `json:"State"`
	Health string `json:"Health"`
	Rollup string `json:"HealthRollup"`
}

// bad: absent parts say nothing of their health.
func (s state) bad() bool {
	return s.State != "Absent" && s.State != "Disabled" && (s.Health == "Warning" || s.Health == "Critical")
}

type collection struct {
	Members []link `json:"Members"`
}

type system struct {
	HostName  string `json:"HostName"`
	Status    state  `json:"Status"`
	Processor struct {
		Status state `json:"Status"`
	} `json:"ProcessorSummary"`
	Memory struct {
		Status state `json:"Status"`
	} `json:"MemorySummary"`
}

type chassis struct {
	Power            link `json:"Power"`
	Thermal          link `json:"Thermal"`
	Environment      link `json:"EnvironmentMetrics"`
	PowerSubsystem   link `json:"PowerSubsystem"`
	ThermalSubsystem link `json:"ThermalSubsystem"`
}

// part is a power supply, a fan or a temperature.
type part struct {
	Name    string   `json:"Name"`
	FanName string   `json:"FanName"` // iLO 4
	Device  string   `json:"DeviceName"`
	Status  state    `json:"Status"`
	Context string   `json:"PhysicalContext"`
	Celsius *float64 `json:"ReadingCelsius"`
	Reading *float64 `json:"Reading"`
	Sensor  string   `json:"DataSourceUri"`
	OEM     struct {
		Hpe, Hp struct { // iLO 5 and later, iLO 4
			Bay int `json:"BayNumber"`
		}
	} `json:"Oem"`
}

func (p part) name() string {
	// HPE gives all its power supplies the same name.
	if bay := cmp.Or(p.OEM.Hpe.Bay, p.OEM.Hp.Bay); bay > 0 && strings.HasPrefix(p.Name, "Hp") {
		return "PSU " + strconv.Itoa(bay)
	}
	return cmp.Or(p.Name, p.FanName, p.Device)
}

func (p part) cpu() bool {
	// A Dell calls them all "Internal" in its recent pages, but not the sensor.
	name := strings.ToUpper(p.name() + " " + path.Base(p.Sensor))
	if strings.Contains(name, "VR") { // the regulators next to it (VRM, VRD), often hotter
		return false
	}
	return strings.EqualFold(p.Context, "CPU") || p.Context == "" && strings.Contains(name, "CPU")
}

func (r *reader) read(ctx context.Context, d gear.Device) (core.Usage, string, error) {
	u, err := r.usage(ctx, d)
	return u, "", err
}

func (r *reader) usage(ctx context.Context, d gear.Device) (core.Usage, error) {
	u := core.Usage{Checked: true}
	get := func(path string, out any) error { return r.get(ctx, d, path, out) }

	var systems, all collection
	if err := get("/redfish/v1/Systems", &systems); err != nil {
		return u, err
	}
	var sum system // the health of the whole, when no part explains it
	if len(systems.Members) > 0 {
		if err := get(systems.Members[0].ID, &sum); err != nil {
			return u, err
		}
	}
	u.Name = sum.HostName
	fault := func(kind string, p part) {
		if p.Status.bad() {
			u.Faults = append(u.Faults, core.Fault{Kind: kind, Part: p.name()})
		}
	}
	fault(core.FaultCPU, part{Status: sum.Processor.Status})
	fault(core.FaultMemory, part{Status: sum.Memory.Status})

	if err := get("/redfish/v1/Chassis", &all); err != nil {
		return u, err
	}
	// A bay may repeat the watts of the server it is in: the first answer is
	// kept, they are never added.
	watts := func(v *float64) {
		if u.Power == nil && v != nil && *v > 0 { // 0: not measured
			u.Power = v
		}
	}
	hot := func(v *float64, p part) {
		if v != nil && *v > 0 && p.Status.State != "Absent" && p.cpu() && (u.CPUTemp == nil || *v > *u.CPUTemp) {
			u.CPUTemp = v
		}
	}
	for _, m := range all.Members[:min(len(all.Members), maxChassis)] {
		var c chassis
		if err := get(m.ID, &c); err != nil {
			return u, err
		}
		if c.Power.ID != "" {
			var x struct {
				Control []struct {
					Watts *float64 `json:"PowerConsumedWatts"`
				} `json:"PowerControl"`
				Supplies []part `json:"PowerSupplies"`
			}
			if err := get(c.Power.ID, &x); err != nil && !missing(err) {
				return u, err
			}
			if len(x.Control) > 0 {
				watts(x.Control[0].Watts)
			}
			for _, p := range x.Supplies {
				fault(core.FaultPower, p)
			}
		} else if c.PowerSubsystem.ID != "" {
			list, err := r.members(ctx, d, c.PowerSubsystem.under("PowerSupplies"))
			if err != nil {
				return u, err
			}
			for _, p := range list {
				fault(core.FaultPower, p)
			}
		}
		if u.Power == nil && c.Environment.ID != "" {
			var x struct {
				Power struct {
					Reading *float64 `json:"Reading"`
				} `json:"PowerWatts"`
			}
			if err := get(c.Environment.ID, &x); err != nil && !missing(err) {
				return u, err
			}
			watts(x.Power.Reading)
		}
		if c.Thermal.ID != "" {
			var x struct {
				Temperatures []part `json:"Temperatures"`
				Fans         []part `json:"Fans"`
			}
			if err := get(c.Thermal.ID, &x); err != nil && !missing(err) {
				return u, err
			}
			for _, p := range x.Temperatures {
				fault(core.FaultTemperature, p)
				hot(p.Celsius, p)
			}
			for _, p := range x.Fans {
				fault(core.FaultFan, p)
			}
		} else if c.ThermalSubsystem.ID != "" {
			var x struct {
				Temperatures []part `json:"TemperatureReadingsCelsius"`
			}
			if err := get(c.ThermalSubsystem.under("ThermalMetrics"), &x); err != nil && !missing(err) {
				return u, err
			}
			for _, p := range x.Temperatures {
				hot(p.Reading, p)
			}
			list, err := r.members(ctx, d, c.ThermalSubsystem.under("Fans"))
			if err != nil {
				return u, err
			}
			for _, p := range list {
				fault(core.FaultFan, p)
			}
		}
	}
	if sum.Status.Rollup != "" {
		sum.Status.Health = sum.Status.Rollup
	}
	if len(u.Faults) == 0 && sum.Status.bad() {
		u.Faults = append(u.Faults, core.Fault{Kind: core.FaultHardware})
	}
	return u, nil
}

// members reads each part of a list; none when the device has no such list.
func (r *reader) members(ctx context.Context, d gear.Device, page string) ([]part, error) {
	var all collection
	if err := r.get(ctx, d, page, &all); err != nil {
		if missing(err) {
			err = nil
		}
		return nil, err
	}
	var out []part
	for _, m := range all.Members[:min(len(all.Members), maxSupplies)] {
		var p part
		if err := r.get(ctx, d, m.ID, &p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func missing(err error) bool {
	var s *httpx.StatusError
	return errors.As(err, &s) && s.Code == http.StatusNotFound
}

func (r *reader) get(ctx context.Context, d gear.Device, path string, out any) error {
	// The paths come from the device: the password only goes to its API.
	if !strings.HasPrefix(path, "/redfish/v1/") || strings.ContainsAny(path, "?#\\ ") || slices.Contains(strings.Split(path, "/"), "..") {
		return fmt.Errorf("unexpected path %q", path)
	}
	host, port := d.Address(443)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+net.JoinHostPort(host, strconv.Itoa(port))+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", r.auth)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("OData-Version", "4.0")
	resp, err := r.client(d).Do(req)
	if err != nil {
		var cert *tls.CertificateVerificationError
		if errors.As(err, &cert) && len(cert.UnverifiedCertificates) > 0 {
			return &gear.CertError{Print: gear.Fingerprint(cert.UnverifiedCertificates[0].Raw)}
		}
		if errors.Is(err, syscall.ECONNREFUSED) {
			return fmt.Errorf("%w: %w", gear.ErrSilent, err)
		}
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("%w: HTTP %d on %s", gear.ErrDenied, resp.StatusCode, path)
	case resp.StatusCode != http.StatusOK:
		return &httpx.StatusError{Code: resp.StatusCode, URL: path}
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxAnswer)).Decode(out)
}
