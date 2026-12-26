package pterodactyl

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

var serverPage = regexp.MustCompile(`^(.*)/server/([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}|[0-9a-f]{8})(?:/.*)?$`)

// ServerPage recognizes the address a customer sees when they open their
// server, on any panel: https://panel.example.net/server/1a2b3c4d.
func ServerPage(u *url.URL) (panel, server string, ok bool) {
	m := serverPage.FindStringSubmatch(u.Path)
	if m == nil || u.Host == "" {
		return "", "", false
	}
	return u.Scheme + "://" + u.Host + strings.TrimRight(m[1], "/"), m[2], true
}

// Outside reads a server on the panel of someone else, with the client key
// of a customer: nothing but what this customer can do.
func Outside(panel, server, clientKey string, tr http.RoundTripper) core.Source {
	c := httpx.New(map[string]string{"Authorization": "Bearer " + clientKey, "Accept": "application/json"})
	c.HTTP.Transport = tr
	a := &Adapter{name: "outside", system: "pterodactyl", baseURL: panel, power: c}
	p, _ := a.place(core.Server{UUID: server})
	return p
}
