package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// PufferPanel counts no ports and its servers cannot be copied: no "0/0
// allocations", and no button that would do nothing.
func TestPufferPanelPages(t *testing.T) {
	for lang, want := range map[string]string{"": "3 serveur(s)", "en": "3 server(s)"} {
		s, st := demoServer(t)
		s.Lang = lang
		inv := demoInventory()
		inv.CollectedAt = demoNow
		ref := func(id string) core.SourceRef {
			return core.SourceRef{System: core.SystemPufferPanel, Instance: "jeux", ID: id}
		}
		inv.Sources = append(inv.Sources, core.SourceInfo{Name: "jeux", System: core.SystemPufferPanel, Kind: core.KindPanel, OK: true})
		inv.Nodes = []core.Node{{Ref: ref("0"), Name: "puffer"}}
		for _, id := range []string{"a", "b", "c"} {
			inv.Servers = append(inv.Servers, core.Server{Ref: ref(id), Name: id, NodeID: "0"})
		}
		if err := st.SaveInventory(t.Context(), inv); err != nil {
			t.Fatal(err)
		}
		h := handler(t, s)
		for page, words := range map[string][]string{"/": {want}, "/infra/nodes": {"puffer"}, "/infra/capacite": {"puffer"},
			"/infra/serveurs/" + url.PathEscape(ref("a").String()): {"PufferPanel"}} {
			_, body := get(t, h, page)
			for _, w := range words {
				if !strings.Contains(body, w) {
					t.Errorf("%q %s: no %q", lang, page, w)
				}
			}
			for _, w := range []string{"0/0", "0 / 0", "/infra/transferts/nouveau?source", "Aucun node n&#39;a la place"} {
				if strings.Contains(body, w) {
					t.Errorf("%q %s shows %q", lang, page, w)
				}
			}
		}
	}
}

// Its backups come without a size: "0 o" would say that they are empty.
func TestBackupsWithoutSize(t *testing.T) {
	for lang, want := range map[string][2]string{"": {"taille non donnée", "au moins "}, "en": {"size not given", "at least "}} {
		s, st := demoServer(t)
		s.Lang = lang
		h := handler(t, s)
		for _, other := range []bool{false, true} { // another source that gives its own
			inv := demoInventory()
			inv.CollectedAt = demoNow
			if !other {
				inv.Backups = nil
			}
			inv.Sources = append(inv.Sources, core.SourceInfo{Name: "sauv", System: "pufferpanel-backups", Kind: core.KindBackup, OK: true})
			inv.Backups = append(inv.Backups, core.Backup{Ref: core.SourceRef{System: "pufferpanel-backups", Instance: "sauv", ID: "1"},
				Name: "avant-maj", CreatedAt: demoNow.Add(-time.Hour), Status: core.BackupOK})
			if err := st.SaveInventory(t.Context(), inv); err != nil {
				t.Fatal(err)
			}
			total := want[0]
			if other {
				total = want[1]
			}
			for page, w := range map[string]string{"/infra/sauvegardes?source=sauv": total, "/systeme/sources": want[0]} {
				_, body := get(t, h, page)
				if !strings.Contains(body, w) {
					t.Errorf("%q %s: no %q", lang, page, w)
				}
				if strings.Contains(body, ">0 o<") || strings.Contains(body, "(0 o)") || strings.Contains(body, "· 0 o") {
					t.Errorf("%q %s shows a size of zero", lang, page)
				}
			}
		}
	}
}
