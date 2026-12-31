package portal

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// A billing system that is down says nothing of a payment: the dates it gave
// before must not become warnings.
func TestNoWarningFromOldData(t *testing.T) {
	now := time.Now().UTC()
	for _, down := range []bool{false, true} {
		inv := inventory(now)
		inv.Services[0].DueDate = now.Add(-time.Hour)
		inv.Sources = []core.SourceInfo{{Name: "main", System: "clientxcms", Kind: core.KindBilling, OK: true}, {Name: "main", System: "s3", Kind: core.KindBackup, OK: true}}
		if down {
			next := &core.Inventory{CollectedAt: now, Servers: inv.Servers, Links: inv.Links,
				Errors:  []core.CollectError{{Source: "main", Err: "down"}},
				Sources: []core.SourceInfo{{Name: "main", System: "clientxcms", Kind: core.KindBilling}, {Name: "main", System: "s3", Kind: core.KindBackup}}}
			core.Keep(next, inv, nil)
			inv = next
		}
		v, err := tenant.NewIndex(inv, nil, nil).View(tenant.Access{Customer: ref("clientxcms", "1").String(), Rights: tenant.OwnerRights()}, now)
		if err != nil {
			t.Fatal(err)
		}
		var kinds []string
		for _, n := range serviceNotices(v.Services, tenant.OwnerRights(), now) {
			kinds = append(kinds, n.Kind)
		}
		want := []string{"service.overdue", "backup.failed", "service.suspended"}
		if down {
			want = want[2:]
		}
		if !slices.Equal(kinds, want) {
			t.Errorf("down %v: %v, want %v", down, kinds, want)
		}
	}
}

// One of their customers is gone: the news of the other one still arrives.
func TestNewsOfTheOtherCustomer(t *testing.T) {
	b := newBench(t)
	srv := b.withMail()
	ctx := context.Background()
	b.must(b.st.CreateClientAccess(ctx, tenant.Access{ID: "gone", Account: "alice", Customer: ref("clientxcms", "99").String(), Rights: tenant.OwnerRights(), CreatedAt: b.now()}))
	b.as("alice").post("/compte/mail", url.Values{"kind": {tenant.MailServices}})
	inv := inventory(b.now())
	inv.Services[0].Status = core.StatusSuspended
	b.must(b.st.SaveInventory(ctx, inv))
	b.later(time.Hour)
	b.must(b.srv.MailNews(ctx))
	contains(t, "news", received(t, srv), "mc-alice est suspendu")
}

func TestRemembered(t *testing.T) {
	note := func(from, to int) (out []notice) {
		for i := from; i < to; i++ {
			out = append(out, notice{Key: fmt.Sprint(i)})
		}
		return out
	}
	keys := remembered(nil, nil, note(0, maxRemembered))
	keys = remembered(keys, note(0, 1), note(maxRemembered, maxRemembered+5))
	if len(keys) != maxRemembered || keys[0] != "0" || slices.Contains(keys, "5") || !slices.Contains(keys, "6") {
		t.Errorf("%d kept: %v", len(keys), keys)
	}
	all := note(0, maxRemembered+50)
	if keys = remembered(nil, all, all); len(keys) != len(all) {
		t.Errorf("%d kept of %d that still show", len(keys), len(all))
	}
}

// ending is a console that ends every action as soon as it is sent.
type ending struct{ *memory.Store }

func (e ending) SendEntry(ctx context.Context, x tenant.Entry) error {
	if err := e.Store.SendEntry(ctx, x); err != nil {
		return err
	}
	at := time.Now()
	x.State, x.Message, x.EndedAt = tenant.EntryDone, tenant.RestartNotSeen, &at
	return e.EndEntry(ctx, x)
}

func TestHistoryOfAnActionOverAtOnce(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	set, err := b.st.PortalSettings(ctx)
	b.must(err)
	set.History, set.Restart = true, true
	b.must(b.st.SavePortalSettings(ctx, set))
	alice := b.as("alice")
	b.srv.Store = ending{b.st}
	alice.post("/services/"+serviceID("100")+"/redemarrer", url.Values{"confirmation": {"oui"}})
	list, err := b.st.ClientEvents(ctx, ref("clientxcms", "1").String())
	b.must(err)
	if len(list) != 1 || list[0].State != tenant.EntryDone || strings.TrimSpace(list[0].Message) == "" {
		t.Errorf("history: %+v", list)
	}
}

// Someone in charge of two customers is told of an incident once, with the
// services of both.
func TestIncidentOfTwoCustomers(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	b.must(b.st.CreateClientAccess(ctx, tenant.Access{ID: "both", Account: "alice", Customer: ref("clientxcms", "2").String(), Parent: "access-bob",
		Rights: tenant.OwnerRights(), CreatedAt: b.now().Add(time.Second)}))
	set, err := b.st.PortalSettings(ctx)
	b.must(err)
	set.Incidents = true
	b.must(b.st.SavePortalSettings(ctx, set))
	b.must(b.st.SaveStatusPage(ctx, status.Page{Title: "T", Public: true}))
	inv := inventory(b.now())
	inv.Nodes = []core.Node{{Ref: ref("pterodactyl", "node-1"), Name: "node"}}
	b.must(b.st.SaveInventory(ctx, inv))
	b.must(b.st.InsertNotice(ctx, status.Notice{ID: "n1", Kind: status.KindIncident, Title: "Panne", Impact: status.Down, Stage: status.Investigating, Public: true,
		StartsAt: b.now(), CreatedAt: b.now(), Machines: []string{ref("pterodactyl", "node-1").String()}}))
	b.later(time.Minute)
	acc, err := b.st.ClientByID(ctx, "alice")
	b.must(err)
	list, ok, err := b.srv.everything(ctx, set, acc)
	b.must(err)
	i := slices.IndexFunc(list, func(n notice) bool { return strings.HasPrefix(n.Key, "notice:n1") })
	if !ok || i < 0 || !strings.Contains(serviceNames(list[i].Services), "mc-alice") || !strings.Contains(serviceNames(list[i].Services), "mc-bob") {
		t.Errorf("ok %v, %d, %+v", ok, i, list)
	}
}
