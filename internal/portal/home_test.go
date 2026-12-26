package portal

import (
	"context"
	"strings"
	"testing"

	branding "github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// The first page opens no more than the access does.
func TestHomeOfACollaborator(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	for name, rights := range map[string]tenant.Rights{
		"backup": {Sections: []string{tenant.SecBackups}, AllServices: true},
		"one":    {Sections: []string{tenant.SecServices}, Services: []string{ref("clientxcms", "101").String()}},
	} {
		b.must(b.st.CreateClient(ctx, tenant.Account{ID: name, Email: name + "@example.net", Name: name, PasswordHash: passwordHash(t)}))
		b.must(b.st.CreateClientAccess(ctx, tenant.Access{ID: "access-" + name, Account: name, Customer: ref("clientxcms", "1").String(), Parent: "access-alice", Rights: rights, CreatedAt: b.now()}))
	}
	_, body, _ := b.as("backup").get("/")
	contains(t, "backups only", body, "Dernière sauvegarde réussie", "la dernière sauvegarde a échoué")
	lacks(t, "backups only", body, "Services actifs", "web-alice", "8.8.4.4", `href="/services`)
	_, body, _ = b.as("one").get("/")
	contains(t, "one service", body, "web-alice", "Services actifs")
	lacks(t, "one service", body, "mc-alice", "Dernière sauvegarde", "/sauvegardes")
}

// Without a complete reading, nothing says that all is well.
func TestHomeSilence(t *testing.T) {
	b := newBench(t)
	bob := b.as("bob")
	const well = "Rien ne demande votre attention."
	_, body, _ := bob.get("/")
	contains(t, "all well", body, well)
	inv := inventory(b.now())
	inv.Sources = append(inv.Sources, core.SourceInfo{Name: "down", Kind: core.KindPanel})
	inv.Sources[0].OK = false
	inv.Customers = inv.Customers[:1] // Bob cannot be read any more
	b.must(b.st.SaveInventory(context.Background(), inv))
	b.later(2 * indexTTL)
	_, body, _ = bob.get("/")
	lacks(t, "unreadable", body, well, "Aucun service à afficher")
	contains(t, "unreadable", body, "Vos services ne sont pas lisibles")
}

// The links of the distribution show until the console sets its own, an
// empty list included.
func TestShortcuts(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	b.srv.Defaults = tenant.Defaults{Theme: "arcade", Mode: "dark", Links: []tenant.Shortcut{{Label: "Boutique <1>", URL: "https://shop.example.com/?a=1&b=2"}}}
	alice := b.as("alice")
	_, body, _ := alice.get("/compte")
	contains(t, "distribution", body, "Boutique &lt;1&gt;", `href="https://shop.example.com/?a=1&amp;b=2"`, "/theme/arcade/dark")
	set, err := b.st.PortalSettings(ctx)
	b.must(err)
	set.Theme, set.Links = "foret", []tenant.Shortcut{}
	b.must(b.st.SavePortalSettings(ctx, set))
	_, body, _ = alice.get("/")
	contains(t, "console", body, "/theme/foret/dark")
	if strings.Contains(body, "Boutique") || strings.Contains(body, "Liens utiles") {
		t.Error("the console removed the links, they still show")
	}
}

// A theme brought from outside dresses the portal, and only a known one.
func TestAddedTheme(t *testing.T) {
	b := newBench(t)
	theme, _ := branding.ThemeOf("foret").File()
	theme.Light.Bg = "#e5ece6"
	b.srv.Defaults = tenant.Defaults{Theme: theme.ID, Themes: []branding.ThemeFile{theme}}
	alice := b.as("alice")
	_, body, _ := alice.get("/")
	contains(t, "distribution", body, "/theme/mon-foret/auto?v=")
	code, css, _ := alice.get("/theme/mon-foret/auto")
	if code != 200 || !strings.Contains(css, "--bg:#e5ece6") {
		t.Errorf("%d %.200s", code, css)
	}
	if code, _, _ := alice.get("/theme/gone/auto"); code != 404 {
		t.Errorf("unknown: %d", code)
	}
	// Changed under the same name: browsers must take the new sheet.
	set, err := b.st.PortalSettings(context.Background())
	b.must(err)
	theme.Light.Bg = "#e6ede7"
	set.Themes = []branding.ThemeFile{theme}
	b.must(b.st.SavePortalSettings(context.Background(), set))
	if _, after, _ := alice.get("/"); after[strings.Index(after, "/theme/"):][:50] == body[strings.Index(body, "/theme/"):][:50] {
		t.Error("the address of the sheet did not change")
	}
}
