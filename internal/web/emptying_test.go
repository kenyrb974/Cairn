package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
)

func TestEmptying(t *testing.T) {
	s, st := demoServer(t)
	// eu2 holds an unlimited server; the two of eu1 fit on eu2.
	h := handler(t, s)
	_, body := get(t, h, emptyingPath)
	for _, w := range []string{"Si tu en vidais une", "eu1", "eu2", "Oui", "Pas en entier", "Il faut au moins sept jours", "par mois"} {
		if !strings.Contains(body, w) {
			t.Errorf("missing %q", w)
		}
	}
	plan := func(id string) string {
		res, body := get(t, h, emptyingPath+"?reserve=0&node="+url.QueryEscape("pterodactyl:eu:"+id))
		if res.StatusCode != http.StatusOK {
			t.Fatalf("plan of %s: %d", id, res.StatusCode)
		}
		_, body, _ = strings.Cut(body, `id="plan"`)
		return body
	}
	if body := plan("1"); !strings.Contains(body, "Tout trouve une place") || !strings.Contains(body, "survie-alice") || strings.Contains(body, "chloe-smp") {
		t.Errorf("plan of eu1:\n%s", body)
	}
	if body := plan("2"); !strings.Contains(body, "Sans limite sur le panel") || !strings.Contains(body, "Reste ici") {
		t.Errorf("plan of eu2:\n%s", body)
	}
	for path, code := range map[string]int{"?node=pterodactyl:eu:99": http.StatusNotFound, "?reserve=80": http.StatusBadRequest, "?reserve=x": http.StatusBadRequest} {
		if res, _ := get(t, h, emptyingPath+path); res.StatusCode != code {
			t.Errorf("%s: %d", path, res.StatusCode)
		}
	}

	// One machine that sleeps, one that works, one measured for too short.
	var list []metrics.Sample
	add := func(id string, hours int, cpu, mem float64) {
		for i := range hours {
			list = append(list, metrics.Sample{Ref: ref("proxmox", "pve", id), Kind: core.UsageNode, Name: id, At: s.Now().Add(-time.Duration(i) * time.Hour), CPU: &cpu, Memory: &mem})
		}
	}
	add("sleepy", 200, 4, 12)
	add("busy", 200, 4, 80)
	add("fresh", 20, 1, 1)
	if err := st.SaveUsage(t.Context(), list); err != nil {
		t.Fatal(err)
	}
	_, body = get(t, h, emptyingPath)
	if !strings.Contains(body, "Machines peu utilisées") || !strings.Contains(body, "sleepy") || strings.Contains(body, "busy") || strings.Contains(body, "fresh") {
		t.Error("the quiet machines are wrong")
	}
}
