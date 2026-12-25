package drift

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
)

func TestAddressRules(t *testing.T) {
	ref := func(id string) core.SourceRef { return core.SourceRef{System: "pterodactyl", Instance: "eu", ID: id} }
	at := netip.MustParseAddrPort("203.0.113.10:25565")
	inv := &core.Inventory{
		Sources:  []core.SourceInfo{{Name: "eu", System: "pterodactyl", Kind: core.KindPanel, OK: true}},
		Servers:  []core.Server{{Ref: ref("1"), Endpoints: []netip.AddrPort{at}}, {Ref: ref("2"), Endpoints: []netip.AddrPort{at}}},
		Reserved: []core.IPReservation{{Addr: at.Addr(), Label: "router"}},
	}
	find := func() (out []Finding) {
		for _, f := range Analyze(inv).Findings {
			if f.Code == "D14" || f.Code == "D15" {
				out = append(out, f)
			}
		}
		return
	}
	if got := find(); len(got) != 0 {
		t.Errorf("without a declared range: %+v", got)
	}
	inv.Ranges = []core.IPRange{{ID: "r", Prefix: netip.MustParsePrefix("203.0.113.0/24")}}
	got := find()
	if len(got) != 2 || got[0].Code != "D14" || got[0].Severity != High || got[0].Address != "203.0.113.10" || !strings.Contains(got[0].Message, "203.0.113.10:25565") ||
		got[1].Code != "D15" || got[1].Severity != Medium {
		t.Errorf("findings: %+v", got)
	}
}
