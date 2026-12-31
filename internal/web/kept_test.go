package web

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// silence saves a reading made while a panel is down.
func silence(t *testing.T, s *Server, source string) {
	t.Helper()
	last, _, err := s.loadInventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	next := *last
	next.CollectedAt = last.CollectedAt.Add(time.Minute)
	next.Sources = slices.Clone(last.Sources)
	for i := range next.Sources {
		if next.Sources[i].Name == source {
			next.Sources[i].OK = false
		}
	}
	next.Servers = slices.DeleteFunc(slices.Clone(last.Servers), func(x core.Server) bool { return x.Ref.Instance == source })
	next.Nodes = slices.DeleteFunc(slices.Clone(last.Nodes), func(x core.Node) bool { return x.Ref.Instance == source })
	next.Links = slices.DeleteFunc(slices.Clone(last.Links), func(l core.Link) bool { return l.Server.Instance == source })
	next.Errors = []core.CollectError{{Source: source, Err: "HTTP 503"}}
	core.Keep(&next, last, nil)
	if err := s.Store.SaveInventory(t.Context(), &next); err != nil {
		t.Fatal(err)
	}
}

func TestServersOfASilentPanelStayInTheConsole(t *testing.T) {
	s, _, f, h := liveServer(t)
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	silence(t, s, "eu")

	page := "/infra/serveurs/" + url.PathEscape("pterodactyl:eu:11")
	res, body := b.get(page)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "la dernière fois qu") || !strings.Contains(body, "Aucune anomalie dans ce qui a pu être lu") {
		t.Errorf("server page: %d", res.StatusCode)
	}
	if _, body := b.get("/infra/serveurs"); !strings.Contains(body, page) {
		t.Error("the server is not in the list")
	}
	if _, body := b.get("/anomalies"); !strings.Contains(body, "Aucune anomalie dans ce qui a pu être lu") && !strings.Contains(body, "D0") {
		t.Error("the anomalies page says that all is well")
	}
	if _, body := b.get("/systeme/sources"); !strings.Contains(body, "Données du") {
		t.Error("the sources page does not date what it shows")
	}

	// The panel is asked again before anything: down, then back.
	f.readErr = &httpx.StatusError{Code: 503, URL: "GET"}
	if res, body := b.get(page + "/redemarrer"); res.StatusCode != http.StatusConflict || !strings.Contains(body, "ne répond pas") {
		t.Errorf("restart while it is down: %d", res.StatusCode)
	}
	f.readErr = nil
	if res, _ := b.get(page + "/redemarrer"); res.StatusCode != http.StatusOK {
		t.Errorf("restart once it is back: %d", res.StatusCode)
	}
	if len(f.calls) != 0 {
		t.Errorf("calls: %v", f.calls)
	}
	inv, _, _ := s.loadInventory(t.Context())
	if got := missingText(inv, "pterodactyl:eu:11"); got != silentText {
		t.Errorf("copy from a silent panel: %s", got)
	}
	if got := missingText(inv, "pterodactyl:eu:999"); got == silentText {
		t.Error("an unknown server is said to be on a silent panel")
	}
}
