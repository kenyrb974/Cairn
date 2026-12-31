package tenant

import (
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// A billing system down for a minute does not take their services away from
// the customers: they see them as they were, and are told so.
func TestServicesOfASilentBillingSystemStay(t *testing.T) {
	ref := func(id string) core.SourceRef {
		return core.SourceRef{System: "clientxcms", Instance: "main", ID: id}
	}
	at := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	inv := &core.Inventory{
		CollectedAt: at,
		Sources:     []core.SourceInfo{{Name: "main", System: "clientxcms", Kind: core.KindBilling, OK: true}},
		Customers:   []core.Customer{{Ref: ref("1"), Email: "a@example.com"}, {Ref: ref("2"), Email: "b@example.com"}},
		Services: []core.Service{{Ref: ref("10"), Name: "One", Status: core.StatusActive, CustomerID: "1", CustomerEmail: "a@example.com"},
			{Ref: ref("20"), Name: "Two", Status: core.StatusActive, CustomerID: "2", CustomerEmail: "b@example.com"}},
	}
	down := &core.Inventory{CollectedAt: at.Add(time.Hour), Errors: []core.CollectError{{Source: "main", Err: "down"}},
		Sources: []core.SourceInfo{{Name: "main", System: "clientxcms", Kind: core.KindBilling}}}
	core.Keep(down, inv, nil)
	v, err := NewIndex(down, nil, nil).View(Access{Customer: ref("1").String(), Rights: OwnerRights()}, at)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Partial || len(v.Services) != 1 || v.Services[0].Name != "One" {
		t.Errorf("partial %v, services %+v", v.Partial, v.Services)
	}
}
