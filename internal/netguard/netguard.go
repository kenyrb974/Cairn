// Package netguard keeps the containers of a node apart. By default no
// container reaches another one of the same Docker network; the links of a
// Plan are the exceptions.
//
// Two programs share the work, so that neither holds much. The reader asks
// Docker for names and addresses, and writes them in a file: it has the
// Docker socket, and no network. The guard reads that file and writes the
// firewall: it has the right to change the network, and no Docker socket.
package netguard

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Link lets one container open connections to a port of another one. The
// answers come back; the other way needs a link of its own.
type Link struct {
	From     string `json:"from"` // name of a container
	To       string `json:"to"`
	Port     uint16 `json:"port"`               // the one inside the container
	Protocol string `json:"protocol,omitempty"` // tcp (default) or udp
}

func (l Link) String() string { return fmt.Sprintf("%s>%s:%d/%s", l.From, l.To, l.Port, l.Protocol) }

// Plan is all that is allowed. Whoever writes it answers for who owns the
// containers: the guard does not know.
type Plan struct {
	Links []Link `json:"links"`
}

// Container is what the reader tells of one.
type Container struct {
	Name      string       `json:"name"`
	Addresses []netip.Addr `json:"addresses"` // on the guarded networks
	// Ports are those published on a private address of the machine only. The
	// others are open to the Internet, so to the containers too.
	Ports []Published `json:"ports,omitempty"`
}

type Published struct {
	Address  netip.Addr `json:"address"`
	Port     uint16     `json:"port"`
	Inside   uint16     `json:"inside"` // the one of the container
	Protocol string     `json:"protocol"`
}

func (p Published) key() string { return fmt.Sprintf("%s . %s . %d", p.Address, p.Protocol, p.Port) }

func (p Published) ok() bool {
	return usable(p.Address) && (p.Protocol == "tcp" || p.Protocol == "udp") && p.Port > 0 && p.Inside > 0
}

func usable(a netip.Addr) bool { return a.IsValid() && !a.Is4In6() && a.Zone() == "" }

var shared = netip.MustParsePrefix("100.64.0.0/10") // of Internet providers, and of some VPNs

func private(a netip.Addr) bool {
	return a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || shared.Contains(a)
}

// Seen is the file of the reader.
type Seen struct {
	At         time.Time   `json:"at"`
	Bridges    []string    `json:"bridges"` // interfaces of the guarded networks
	Containers []Container `json:"containers"`
	Held       []Hold      `json:"held,omitempty"` // of the last day
}

const (
	maxFile  = 8 << 20
	maxLinks = 20000
	// SeenFor: with an older file, addresses may belong to somebody else.
	SeenFor = 2 * time.Minute
)

var (
	nameRE   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
	bridgeRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,14}$`) // what goes in a rule
)

// Check refuses a plan the guard could not apply as it is written.
func (p *Plan) Check() error {
	if len(p.Links) > maxLinks {
		return fmt.Errorf("%d links, %d at most", len(p.Links), maxLinks)
	}
	for i := range p.Links {
		l := &p.Links[i]
		if l.Protocol == "" {
			l.Protocol = "tcp"
		}
		if !nameRE.MatchString(l.From) || !nameRE.MatchString(l.To) || l.From == l.To || l.Port == 0 || l.Protocol != "tcp" && l.Protocol != "udp" {
			return fmt.Errorf("link %d: it needs two different containers, a port, and tcp or udp", i+1)
		}
	}
	return nil
}

func (s *Seen) bridgesOK() bool {
	return len(s.Bridges) > 0 && !slices.ContainsFunc(s.Bridges, func(b string) bool { return !bridgeRE.MatchString(b) })
}

func (s *Seen) check(now time.Time) error {
	if age := now.Sub(s.At); age > SeenFor || age < -SeenFor {
		return fmt.Errorf("the list of containers dates from %s: is the reader running?", s.At.Format(time.RFC3339))
	}
	if !s.bridgesOK() {
		return errors.New("the list of containers names no usable network")
	}
	owner := map[netip.Addr]string{}
	names := map[string]bool{}
	for _, c := range s.Containers {
		if !nameRE.MatchString(c.Name) || names[c.Name] {
			return fmt.Errorf("container name refused: %q", c.Name)
		}
		names[c.Name] = true
		for _, a := range c.Addresses {
			if !usable(a) || owner[a] != "" {
				return fmt.Errorf("address %s of %s refused: not usable, or given twice", a, c.Name)
			}
			owner[a] = c.Name
		}
		if slices.ContainsFunc(c.Ports, func(p Published) bool { return !p.ok() }) {
			return fmt.Errorf("published port of %s refused", c.Name)
		}
	}
	return nil
}

func readJSON(path string, v any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return err
	}
	if len(raw) > maxFile {
		return fmt.Errorf("%s: too big", path)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields() // a misspelt field must not pass for "nothing allowed"
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// writeJSON replaces a file at once: its reader never sees half of it.
func writeJSON(path string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if err == nil {
		err = f.Chmod(0o644)
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// pair is a link once names are addresses.
type pair struct {
	from, to netip.Addr
	proto    string
	port     uint16
}

// resolve gives the addresses of the links. A container that does not run has
// none: missing counts those links, which wait for it.
func resolve(p Plan, s Seen) (out []pair, missing int) {
	at := map[string]Container{}
	for _, c := range s.Containers {
		at[c.Name] = c
	}
	have := map[pair]bool{}
	for _, l := range p.Links {
		found := false
		add := func(from, to netip.Addr, port uint16) {
			if from.Is4() != to.Is4() {
				return
			}
			found = true
			if x := (pair{from, to, l.Protocol, port}); !have[x] {
				have[x] = true
				out = append(out, x)
			}
		}
		for _, from := range at[l.From].Addresses {
			for _, to := range at[l.To].Addresses {
				add(from, to, l.Port)
			}
			for _, p := range at[l.To].Ports {
				if p.Inside == l.Port && p.Protocol == l.Protocol {
					add(from, p.Address, p.Port)
				}
			}
		}
		if !found {
			missing++
		}
	}
	slices.SortFunc(out, func(a, b pair) int { return strings.Compare(a.String(), b.String()) })
	return out, missing
}

// selves are the ways a container reaches its own published ports: Docker sends
// them out and back, and nobody else is concerned.
func selves(s Seen) (out []pair) {
	for _, c := range s.Containers {
		for _, p := range c.Ports {
			if !p.ok() {
				continue
			}
			for _, a := range c.Addresses {
				if usable(a) && a.Is4() == p.Address.Is4() {
					out = append(out, pair{a, a, p.Protocol, p.Inside}, pair{a, p.Address, p.Protocol, p.Port})
				}
			}
		}
	}
	return out
}

func (p pair) String() string { return fmt.Sprintf("%s . %s . %s . %d", p.from, p.to, p.proto, p.port) }
