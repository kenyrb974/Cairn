package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestOfferProfit(t *testing.T) {
	s, _ := demoServer(t)
	h := handler(t, s)
	_, body := get(t, h, offerProfitPath)
	for _, w := range []string{"Offre par offre", "Minecraft 4 Go", "Place non vendue", "Sans offre connue"} {
		if !strings.Contains(body, w) {
			t.Errorf("missing %q", w)
		}
	}
	_, body = get(t, h, offerProfitPath+"?offre="+url.QueryEscape("Minecraft 4 Go"))
	for _, w := range []string{"Service par service", "survie-alice", "la mémoire de son serveur"} {
		if !strings.Contains(body, w) {
			t.Errorf("one offer: missing %q", w)
		}
	}
	if res, _ := get(t, h, offerProfitPath+"?offre=nope"); res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown offer: %d", res.StatusCode)
	}
}
