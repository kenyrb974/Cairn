package netguard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

// Reader asks Docker for the containers of some networks. It only reads, but
// Docker makes no difference between accounts: who holds its socket could do
// anything. Hence a program apart, that listens to nobody.
type Reader struct {
	client   *http.Client
	networks []string
	last     Seen // so that it knows who had an address before
}

func NewReader(socket string, networks []string) *Reader {
	return &Reader{networks: networks, client: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		}}}}
}

func (r *Reader) get(ctx context.Context, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+path, nil)
	if err != nil {
		return nil, err
	}
	res, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("docker: %s: %s", path, res.Status)
	}
	return res, nil
}

func (r *Reader) list(ctx context.Context, path string, v any) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := r.get(ctx, path)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(v)
}

// Read lists the running containers and their addresses.
func (r *Reader) Read(ctx context.Context) (Seen, error) {
	s := Seen{At: time.Now().UTC()}
	type network struct {
		Name, ID, Driver string
		Options          map[string]string
	}
	var nets []network
	if err := r.list(ctx, "/networks", &nets); err != nil {
		return s, err
	}
	for _, name := range r.networks {
		i := slices.IndexFunc(nets, func(n network) bool { return n.Name == name })
		if i < 0 {
			return s, fmt.Errorf("docker has no network named %q", name)
		}
		n := nets[i]
		if n.Driver != "bridge" || len(n.ID) < 12 {
			return s, fmt.Errorf("network %q: only the bridge driver can be guarded", name)
		}
		bridge := n.Options["com.docker.network.bridge.name"]
		if bridge == "" {
			bridge = "br-" + n.ID[:12]
		}
		s.Bridges = append(s.Bridges, bridge)
	}
	var list []struct {
		Names []string
		Ports []struct {
			IP, Type                string
			PrivatePort, PublicPort uint16
		}
		NetworkSettings struct {
			Networks map[string]struct{ IPAddress, GlobalIPv6Address string }
		}
	}
	if err := r.list(ctx, "/containers/json", &list); err != nil { // those that run
		return s, err
	}
	for _, c := range list {
		if len(c.Names) == 0 {
			continue
		}
		out := Container{Name: strings.TrimPrefix(c.Names[0], "/")}
		for _, name := range r.networks {
			at, ok := c.NetworkSettings.Networks[name]
			if !ok {
				continue
			}
			for _, a := range []string{at.IPAddress, at.GlobalIPv6Address} {
				if ip, err := netip.ParseAddr(a); err == nil {
					out.Addresses = append(out.Addresses, ip)
				}
			}
		}
		for _, p := range c.Ports {
			a, err := netip.ParseAddr(p.IP)
			x := Published{a, p.PublicPort, p.PrivatePort, p.Type}
			if err == nil && private(a) && x.ok() && !slices.Contains(out.Ports, x) {
				out.Ports = append(out.Ports, x)
			}
		}
		if len(out.Addresses) > 0 {
			s.Containers = append(s.Containers, out)
		}
	}
	slices.SortFunc(s.Containers, func(a, b Container) int { return strings.Compare(a.Name, b.Name) })
	s.remember(r.last)
	r.last = s
	return s, nil
}

// Follow writes the list in a file every half minute, and as soon as a
// container joins or leaves a network.
func (r *Reader) Follow(ctx context.Context, path string, logf func(string, ...any)) {
	wake := make(chan struct{}, 1)
	go r.events(ctx, wake)
	failing := false
	if err := readJSON(path, &r.last); err != nil {
		r.last = Seen{}
		if !errors.Is(err, os.ErrNotExist) {
			logf("who had each address before is forgotten: %v", err)
		}
	}
	for ctx.Err() == nil {
		s, err := r.Read(ctx)
		if err == nil {
			err = writeJSON(path, s)
		}
		switch {
		case ctx.Err() != nil:
			return
		case err != nil && !failing:
			logf("containers not listed, trying again: %v", err)
		case err == nil && failing:
			logf("containers are listed again")
		}
		failing = err != nil
		wait := 30 * time.Second
		if failing {
			wait = 5 * time.Second
		}
		select {
		case <-ctx.Done():
		case <-wake:
		case <-time.After(wait):
		}
	}
}

func (r *Reader) events(ctx context.Context, wake chan<- struct{}) {
	tell := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	// Docker tells that a container joins a network before it lists it as
	// running: "start" comes once it does.
	filter := url.Values{"filters": {`{"type":["network","container"],"event":["connect","disconnect","start","die"]}`}}.Encode()
	for ctx.Err() == nil {
		if res, err := r.get(ctx, "/events?"+filter); err == nil {
			tell() // something may have changed before
			dec := json.NewDecoder(res.Body)
			for {
				var e json.RawMessage
				if dec.Decode(&e) != nil {
					break
				}
				tell()
			}
			res.Body.Close()
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second): // Docker restarts
		}
	}
}
