package portal

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/tenant"
)

func TestUsage(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	save := func(customer, service string, cpu float64) {
		u := tenant.Usage{Customer: ref("clientxcms", customer).String(), Service: serviceID(service), At: b.now(), CPU: &cpu, MemoryUsed: 3 << 30, ExpiresAt: b.now().Add(tenant.UsageTTL)}
		for _, p := range tenant.UsagePeriods {
			start := p.Start(b.now())
			u.Curves = append(u.Curves, tenant.UsageCurve{Period: p.Key, Start: start, Points: []metrics.Point{
				{At: start, CPU: &metrics.Value{Avg: cpu, Max: cpu + 1}}, {At: start.Add(p.Slice), CPU: &metrics.Value{Avg: cpu, Max: cpu + 1}}, {At: start.Add(p.Length)}}})
		}
		b.must(b.st.SaveClientUsage(ctx, u))
	}
	alice, bob := b.as("alice"), b.as("bob")
	mine, his := "/statistiques/"+serviceID("100"), "/statistiques/"+serviceID("200")
	_, body, _ := alice.get(mine)
	contains(t, "none yet", body, "Aucune mesure")
	save("1", "100", 41)
	save("2", "200", 77)

	_, body, _ = alice.get("/statistiques")
	contains(t, "list", body, "41 %", mine)
	lacks(t, "list", body, "77 %", his)
	for _, q := range []string{"", "?periode=7d", "?periode=x"} {
		_, body, _ = alice.get(mine + q)
		contains(t, "curves"+q, body, "41 %", "<svg", "Processeur", "42 %")
	}
	_, body, _ = alice.get("/services/" + serviceID("100"))
	contains(t, "service", body, mine)
	if code, body, _ := bob.get(mine); code != 404 || strings.Contains(body, "41 %") {
		t.Errorf("Bob: %d", code)
	}

	// A collaborator sees those of the services they were given.
	b.must(b.st.CreateClient(ctx, tenant.Account{ID: "carl", Email: "carl@example.net", Name: "carl", PasswordHash: passwordHash(t), CreatedAt: b.now()}))
	b.must(b.st.CreateClientAccess(ctx, tenant.Access{ID: "access-carl", Account: "carl", Customer: ref("clientxcms", "1").String(), Parent: "access-alice",
		Rights: tenant.Rights{Services: []string{ref("clientxcms", "101").String()}, Sections: []string{tenant.SecServices, tenant.SecStatistics}}, CreatedAt: b.now()}))
	carl := b.as("carl")
	_, body, _ = carl.get("/statistiques")
	lacks(t, "another service", body, "41 %")
	if code, _, _ := carl.get(mine); code != 404 {
		t.Errorf("another service: %d", code)
	}

	token, _ := b.token(alice, "statistics")
	narrow, _ := b.token(alice, "services")
	path := "/services/" + serviceID("100") + "/usage"
	code, body := b.api(token, path+"?period=7d")
	contains(t, "api", body, `"cpu_pct":41`, `"slice_seconds":14400`, `"memory_pct":null`)
	if code != 200 {
		t.Errorf("api: %d", code)
	}
	for name, c := range map[string]struct {
		token, path string
		code        int
	}{"right": {narrow, path, 403}, "period": {token, path + "?period=2y", 400}, "another": {token, "/services/" + serviceID("200") + "/usage", 404}} {
		if code, _ := b.api(c.token, c.path); code != c.code {
			t.Errorf("%s: %d", name, code)
		}
	}
	contains(t, "api", body, `"players":null`)
	lacks(t, "players", body, "Joueurs connectés")

	// Players, when the hoster counts them and shows it.
	_, body, _ = alice.get("/statistiques")
	contains(t, "not counted", body, "Les joueurs connectés ne sont pas mesurés")
	cpu, players := 41.0, 7.0
	u := tenant.Usage{Customer: ref("clientxcms", "1").String(), Service: serviceID("100"), At: b.now(), CPU: &cpu, Players: &players, PlayersMax: 20, ExpiresAt: b.now().Add(tenant.UsageTTL)}
	start := tenant.UsagePeriods[0].Start(b.now())
	u.Curves = []tenant.UsageCurve{{Period: tenant.UsagePeriods[0].Key, Start: start, Points: []metrics.Point{{At: start, Players: &metrics.Value{Avg: 6, Max: 9}}}}}
	b.must(b.st.SaveClientUsage(ctx, u))
	_, body, _ = alice.get("/statistiques")
	contains(t, "counted", body, "7 / 20")
	lacks(t, "counted", body, "ne sont pas mesurés")
	_, body, _ = alice.get(mine)
	contains(t, "players", body, "Joueurs connectés", "20", "<svg")
	_, body = b.api(token, path)
	contains(t, "api", body, `"players":7`, `"players_max":20`)
	b.later(25 * time.Hour)
	_, body, _ = b.as("alice").get(mine)
	contains(t, "old", body, "Aucune mesure")
}
