package web

import (
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// Each customer who has an account gets the measures of the servers that are
// surely and only theirs.
func TestPublishUsage(t *testing.T) {
	s, st := demoServer(t)
	demoUsage(t, st, s.Now())
	ctx := t.Context()
	usage := func(customer string) []tenant.Usage {
		t.Helper()
		if err := s.publishUsage(ctx); err != nil {
			t.Fatal(err)
		}
		list, err := st.ClientUsage(ctx, customer)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	const alice = "clientxcms:main:1"
	if err := st.CreateClientAccess(ctx, tenant.Access{ID: "a", Account: "a", Customer: alice, Rights: tenant.OwnerRights(), CreatedAt: s.Now()}); err != nil {
		t.Fatal(err)
	}
	if n := usage(alice); len(n) != 0 {
		t.Errorf("portal closed: %d", len(n))
	}
	if err := st.SavePortalSettings(ctx, tenant.Settings{Open: true}); err != nil {
		t.Fatal(err)
	}
	list := usage(alice)
	if len(list) != 1 || list[0].Service != tenant.ID("clientxcms:main:101") || list[0].CPU == nil || !list[0].ExpiresAt.After(s.Now()) {
		t.Fatalf("%+v", list)
	}
	for _, p := range tenant.UsagePeriods {
		c := list[0].Curve(p.Key)
		if c == nil || len(c.Points) < 5 || len(c.Points) > int(p.Length/p.Slice) || c.Points[0].CPU == nil {
			t.Errorf("%s: %+v", p.Key, c)
		}
	}
	// Long curves are made again once an hour only, and for the same server.
	u, now := list[0], s.Now()
	month := tenant.UsagePeriods[2]
	if lastCurve(list, u, month, month.Start(now), now) == nil {
		t.Error("made again at once")
	}
	if lastCurve(list, u, month, month.Start(now), now.Add(time.Hour)) != nil || lastCurve(list, u, tenant.UsagePeriods[0], tenant.UsagePeriods[0].Start(now), now) != nil {
		t.Error("an old curve is kept")
	}
	u.Server = "another"
	if lastCurve(list, u, month, month.Start(now), now) != nil {
		t.Error("the curve of another server")
	}
	if n, _ := st.ClientUsage(ctx, "clientxcms:main:2"); len(n) != 0 {
		t.Error("a customer without an account")
	}

	// Another customer's service on the same server: nobody's any more.
	inv, err := st.LatestInventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	shared := *inv
	shared.CollectedAt = inv.CollectedAt.Add(time.Second)
	shared.Links = append(append([]core.Link{}, inv.Links...), core.Link{Service: ref("clientxcms", "main", "102"), Server: ref("pterodactyl", "eu", "11"), Method: core.LinkExternalID})
	if err := st.SaveInventory(ctx, &shared); err != nil {
		t.Fatal(err)
	}
	before := list[0].At
	demoUsage(t, st, s.Now().Add(time.Minute))
	if list := usage(alice); len(list) != 1 || !list[0].At.Equal(before) {
		t.Errorf("shared server measured again: %+v", list)
	}
}
