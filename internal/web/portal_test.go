package web

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/mailer/mailertest"
	"github.com/kenyrb974/cairn/internal/oidc/oidctest"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

const (
	alicePage = "/facturation/clients/clientxcms:main:1"
	bobPage   = "/facturation/clients/clientxcms:main:2"
	portalSet = "/systeme/espace-client"
)

// Asking for a second factor needs the key the portal seals it with.
func TestPortalSecondFactorRequired(t *testing.T) {
	s, st, _, h := liveServer(t)
	boss := &browser{t: t, h: h}
	boss.login("keny", testPassword)
	form := url.Values{"title": {"T"}, "second_factor": {"1"}}
	s.PortalBox = nil
	if res, _ := boss.post(portalSet, portalSet, form); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("without a key: %d", res.StatusCode)
	}
	s.PortalBox = &secret.Box{Path: filepath.Join(t.TempDir(), "portal.key")}
	boss.post(portalSet, portalSet, form)
	if set, _ := st.PortalSettings(context.Background()); !set.SecondFactor || s.PortalBox.Ready() != nil {
		t.Errorf("not required, or no key made: %+v", set)
	}
	boss.post(portalSet, portalSet, url.Values{"title": {"T"}})
	if set, _ := st.PortalSettings(context.Background()); set.SecondFactor {
		t.Error("cannot be turned off")
	}
}

// The console makes the key of the notifications, once, and again only when
// it can no longer be read.
func TestPortalApp(t *testing.T) {
	s, st, _, h := liveServer(t)
	s.PortalBox = &secret.Box{Path: filepath.Join(t.TempDir(), "portal.key")}
	set := func() tenant.Settings {
		t.Helper()
		v, err := st.PortalSettings(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	if _, body := b.post(portalSet, portalSet, url.Values{"title": {"T"}, "app": {"1"}}); !strings.Contains(body, "adresse publique") || set().App {
		t.Error("accepted without a public address")
	}
	form := url.Values{"title": {"T"}, "app": {"1"}, "public_url": {"https://clients.example.com"}}
	b.post(portalSet, portalSet, form)
	first := set()
	if !first.App || first.PushKey == nil {
		t.Fatalf("%+v", first)
	}
	if _, err := first.PushKey.Open(s.PortalBox); err != nil {
		t.Fatal(err)
	}
	b.post(portalSet, portalSet, url.Values{"title": {"T"}, "public_url": {"https://clients.example.com"}})
	if off := set(); off.App || off.PushKey == nil || *off.PushKey != *first.PushKey {
		t.Errorf("off: %+v", off)
	}
	b.post(portalSet, portalSet, form)
	if on := set(); !on.App || *on.PushKey != *first.PushKey {
		t.Error("the key changed: every customer would have to start again")
	}
	s.PortalBox = &secret.Box{Path: filepath.Join(t.TempDir(), "other.key")}
	b.post(portalSet, portalSet, form)
	if on := set(); *on.PushKey == *first.PushKey {
		t.Error("a key nobody can open was kept")
	}
}

func TestPortalSettings(t *testing.T) {
	s, st, _, h := liveServer(t)
	s.PortalBox = &secret.Box{Env: strings.Repeat("p", 40)}
	ctx := context.Background()
	boss := &browser{t: t, h: h}
	boss.login("keny", testPassword)
	for name, form := range map[string]url.Values{
		"open without an address": {"open": {"1"}, "title": {"T"}},
		"plain http":              {"public_url": {"http://clients.example.com"}},
		"with a path":             {"public_url": {"https://example.com/clients"}},
		"script as a contact":     {"support": {"javascript:alert(1)"}},
		"unknown theme":           {"theme": {"x"}},
		"unknown mode":            {"mode": {"x"}},
		"script as a panel":       {"panel:pterodactyl:eu": {"javascript:alert(1)"}},
	} {
		res, body := boss.post(portalSet, portalSet, form)
		if res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
		if !strings.Contains(body, `<span class="badge badge-muted">Fermé</span>`) {
			t.Errorf("%s: a portal still closed is not shown as closed", name)
		}
	}
	boss.post(portalSet, portalSet, url.Values{"open": {"1"}, "title": {"Mes clients"}, "public_url": {"https://clients.example.com/"}, "support": {"aide@example.com"}, "theme": {"foret"}, "mode": {"dark"}})
	if set, err := st.PortalSettings(ctx); err != nil || set.Theme != "foret" || set.Mode != "dark" || !set.Open || set.PublicURL != "https://clients.example.com" || set.Support != "aide@example.com" {
		t.Fatalf("settings: %+v, %v", set, err)
	}
	if _, body := boss.post(portalSet, portalSet, url.Values{"public_url": {"http://clients.example.com"}}); !strings.Contains(body, `<span class="badge badge-ok">Ouvert</span>`) {
		t.Error("closing was refused: the portal is still open, and not shown as open")
	}

	sso := oidctest.New()
	defer sso.Close()
	good := url.Values{"id": {"sso"}, "label": {"Mon SSO"}, "issuer": {sso.URL}, "client_id": {"cairn"}, "client_secret": {"very-secret-value"}, "match_email": {"1"}}
	with := func(k, v string) url.Values {
		out := url.Values{}
		for key, val := range good {
			out[key] = val
		}
		out.Set(k, v)
		return out
	}
	for name, form := range map[string]url.Values{
		"name": with("id", "../x"), "address": with("issuer", "http://sso.example.com"), "wrong issuer": with("issuer", sso.URL+"/other"), "no secret": with("client_secret", " "),
	} {
		res, body := boss.post(portalSet, portalSet+"/connexions", form)
		if res.StatusCode != http.StatusUnprocessableEntity || strings.Contains(body, "very-secret-value") {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	boss.post(portalSet, portalSet+"/connexions", good)
	set, _ := st.PortalSettings(ctx)
	if len(set.Providers) != 1 || !set.Providers[0].MatchEmail || strings.Contains(set.Providers[0].SealedSecret, "very-secret") {
		t.Fatalf("providers: %+v", set.Providers)
	}
	if plain, err := s.PortalBox.Open(set.Providers[0].SealedSecret, set.Providers[0].SecretContext()); err != nil || plain != "very-secret-value" {
		t.Errorf("sealed secret: %q, %v", plain, err)
	}
	_, body := boss.get(portalSet)
	if !strings.Contains(body, "https://clients.example.com/connexion/externe/sso/retour") || strings.Contains(body, "very-secret") || strings.Contains(body, set.Providers[0].SealedSecret) {
		t.Error("the page lacks the return address, or shows the secret")
	}
	if res, _ := boss.post(portalSet, portalSet+"/connexions", good); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("same name twice: %d", res.StatusCode)
	}
	// Saving the first form keeps the providers.
	boss.post(portalSet, portalSet, url.Values{"title": {"X"}, "public_url": {"https://clients.example.com"}})
	if set, _ = st.PortalSettings(ctx); set.Open || len(set.Providers) != 1 {
		t.Errorf("after closing: %+v", set)
	}
	boss.post(portalSet, portalSet+"/connexions/sso/retirer", url.Values{})
	if set, _ = st.PortalSettings(ctx); len(set.Providers) != 0 {
		t.Errorf("after removal: %+v", set)
	}
	ev, _ := st.ListAudit(ctx, store.AuditFilter{})
	for _, e := range ev {
		if strings.Contains(e.Detail, "very-secret") {
			t.Error("the audit log holds the secret")
		}
	}
}

func TestPortalSite(t *testing.T) {
	s, st, _, h := liveServer(t)
	s.PortalBox = &secret.Box{Env: strings.Repeat("p", 40)}
	ctx := context.Background()
	boss := &browser{t: t, h: h}
	boss.login("keny", testPassword)
	good := url.Values{"id": {"site"}, "label": {"Mon site"}, "issuer": {"https://www.example.com/client/connexion"}, "billing": {"clientxcms:main"}}
	refused := func(name, field, value string) {
		t.Helper()
		form := url.Values{}
		for k, v := range good {
			form[k] = v
		}
		if field != "" {
			form.Set(field, value)
		}
		if res, _ := boss.post(portalSet, portalSet+"/site", form); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	refused("no public address", "", "")
	if err := st.SavePortalSettings(ctx, tenant.Settings{PublicURL: "https://clients.example.com"}); err != nil {
		t.Fatal(err)
	}
	refused("plain http", "issuer", "http://www.example.com/x")
	refused("with a query", "issuer", "https://www.example.com/x?a=b")
	refused("unknown billing", "billing", "whmcs:other")
	boss.post(portalSet, portalSet+"/site", good)
	_, body := boss.get(portalSet)
	key := regexp.MustCompile(`<code class="secret">([^<]+)</code>`).FindStringSubmatch(body)
	set, _ := st.PortalSettings(ctx)
	if key == nil || len(set.Providers) != 1 {
		t.Fatalf("key %v, providers %+v", key, set.Providers)
	}
	p := set.Providers[0]
	if plain, err := s.PortalBox.Open(p.SealedSecret, p.SecretContext()); err != nil || plain != key[1] || p.Kind != tenant.KindSite {
		t.Errorf("sealed key: %v, %+v", err, p)
	}
	_, body = boss.get(portalSet)
	if strings.Contains(body, key[1]) || !strings.Contains(body, "https://clients.example.com/connexion/externe/site/lien") {
		t.Error("the key is shown twice, or the address is missing")
	}
	refused("same name twice", "", "")
	ev, _ := st.ListAudit(ctx, store.AuditFilter{})
	for _, e := range ev {
		if strings.Contains(e.Detail, key[1]) {
			t.Error("the audit log holds the key")
		}
	}
}

func TestPortalSiteMoves(t *testing.T) {
	s, st, _, h := liveServer(t)
	s.PortalBox = &secret.Box{Env: strings.Repeat("p", 40)}
	ctx := context.Background()
	boss := &browser{t: t, h: h}
	boss.login("keny", testPassword)
	const one, two = "https://www.example.com/connexion", "https://client.example.com/connexion"
	if err := st.SavePortalSettings(ctx, tenant.Settings{PublicURL: "https://clients.example.com"}); err != nil {
		t.Fatal(err)
	}
	provider := func() tenant.Provider {
		t.Helper()
		set, err := st.PortalSettings(ctx)
		if err != nil || len(set.Providers) != 1 {
			t.Fatalf("providers: %+v, %v", set.Providers, err)
		}
		return set.Providers[0]
	}
	shown := func() string {
		_, body := boss.get(portalSet)
		if m := regexp.MustCompile(`<code class="secret">([^<]+)</code>`).FindStringSubmatch(body); m != nil {
			return m[1]
		}
		return ""
	}
	holds := func(key string) {
		t.Helper()
		p := provider()
		if plain, err := s.PortalBox.Open(p.SealedSecret, p.SecretContext()); err != nil || key == "" || plain != key {
			t.Errorf("the site has another key: %v", err)
		}
	}
	add := url.Values{"id": {"site"}, "label": {"Mon site"}, "issuer": {one}, "billing": {"clientxcms:main"}}
	boss.post(portalSet, portalSet+"/site", add)
	key, link := shown(), provider().Key()
	acc := tenant.Account{ID: "a1", Email: "eve@example.net", Name: "Eve", Identities: []tenant.Identity{{Provider: link, Subject: "3"}}}
	if err := st.CreateClient(ctx, acc); err != nil {
		t.Fatal(err)
	}

	// Moving is a decision: nothing changes without it.
	move := url.Values{"label": {"Mon site"}, "issuer": {two}}
	if res, _ := boss.post(portalSet, portalSet+"/connexions/site", move); res.StatusCode != http.StatusUnprocessableEntity || provider().Issuer != one {
		t.Errorf("moved without a confirmation: %d", res.StatusCode)
	}
	move.Set("same_site", "1")
	boss.post(portalSet, portalSet+"/connexions/site", move)
	if p := provider(); p.Issuer != two || p.Origin != one || p.Key() != link {
		t.Errorf("moved: %+v", p)
	}
	holds(key)
	shown()
	boss.post(portalSet, portalSet+"/connexions/site", url.Values{"label": {"Mon site"}, "issuer": {two}, "new_key": {"1"}})
	if fresh := shown(); fresh == key || provider().Key() != link {
		t.Error("no new key, or the accounts are lost")
	} else {
		holds(fresh)
	}

	// Removing it would lock Eve out: Cairn says so first.
	res, body := boss.post(portalSet, portalSet+"/connexions/site/retirer", url.Values{})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "aucun autre moyen") || provider().ID != "site" {
		t.Errorf("removed without a warning: %d", res.StatusCode)
	}
	boss.post(portalSet, portalSet+"/connexions/site/retirer", url.Values{"confirm": {"1"}})
	if set, _ := st.PortalSettings(ctx); len(set.Providers) != 0 {
		t.Fatalf("not removed: %+v", set.Providers)
	}
	if _, body := boss.get(portalSet); !strings.Contains(body, one) {
		t.Error("the address to put it back is not said")
	}

	// Back with its accounts: the former address and a confirmation.
	add.Set("issuer", two)
	refused := func(name, previous, same string) {
		t.Helper()
		add.Set("previous", previous)
		add.Set("same_site", same)
		if res, _ := boss.post(portalSet, portalSet+"/site", add); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	refused("an address nobody is linked to", "https://other.example.com/x", "1")
	refused("not confirmed", one, "")
	refused("plain http", "http://www.example.com/connexion", "1")
	add.Set("same_site", "1")
	add.Set("previous", one)
	boss.post(portalSet, portalSet+"/site", add)
	if p := provider(); p.Key() != link || p.Issuer != two {
		t.Errorf("put back: %+v", p)
	}
	ev, _ := st.ListAudit(ctx, store.AuditFilter{})
	if !slices.ContainsFunc(ev, func(e store.AuditEvent) bool { return strings.Contains(e.Detail, "comptes liés depuis "+one) }) {
		t.Error("the audit log does not say where the accounts come from")
	}
}

func TestPortalAccess(t *testing.T) {
	s, st, _, h := liveServer(t)
	ctx := context.Background()
	boss := &browser{t: t, h: h}
	boss.login("keny", testPassword)
	if _, body := boss.get(alicePage); !strings.Contains(body, "Espace client") || strings.Contains(body, "Créer un accès") {
		t.Error("an invitation is offered before the public address is set")
	}
	if err := st.SavePortalSettings(ctx, tenant.Settings{Open: true, PublicURL: "https://clients.example.com"}); err != nil {
		t.Fatal(err)
	}
	// The address typed in the form is ignored: the billing decides.
	boss.post(alicePage, alicePage+"/espace/inviter", url.Values{"email": {"thief@example.net"}})
	_, body := boss.get(alicePage)
	link := regexp.MustCompile(`https://clients\.example\.com/invitation/([A-Za-z0-9_-]+)`).FindStringSubmatch(body)
	if link == nil {
		t.Fatalf("no link: %s", body)
	}
	if _, body := boss.get(alicePage); strings.Contains(body, link[1]) {
		t.Error("the link is shown twice")
	}
	i, err := tenant.OpenInvite(ctx, st, link[1], s.Now())
	if err != nil || i.Email != "alice@example.net" || !i.Owner || i.Customer != "clientxcms:main:1" {
		t.Fatalf("invite: %+v, %v", i, err)
	}
	// Through the page of another customer: not found.
	if res, _ := boss.post(bobPage, bobPage+"/espace/"+i.ID+"/annuler", url.Values{}); res.StatusCode != http.StatusNotFound {
		t.Errorf("invite of Alice cancelled from Bob: %d", res.StatusCode)
	}
	acc, access, err := tenant.Join(ctx, st, i, "Alice", "old-hash", nil, s.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"retirer", "mot-de-passe", "2fa/retirer"} {
		if res, _ := boss.post(bobPage, bobPage+"/espace/"+access.ID+"/"+action, url.Values{}); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s of Alice from Bob: %d", action, res.StatusCode)
		}
	}
	since := time.Now().UTC()
	if err := st.SetClientTOTP(ctx, access.Account, "v1:x", &since, nil); err != nil {
		t.Fatal(err)
	}
	if _, body := boss.get(alicePage); !strings.Contains(body, "/2fa/retirer") {
		t.Error("no way to remove the second factor of a lost phone")
	}
	boss.post(alicePage, alicePage+"/espace/"+access.ID+"/2fa/retirer", url.Values{})
	if acc, err := st.ClientByID(ctx, access.Account); err != nil || acc.HasTOTP() {
		t.Errorf("second factor: %v", err)
	}
	boss.post(alicePage, alicePage+"/espace/"+access.ID+"/mot-de-passe", url.Values{})
	_, body = boss.get(alicePage)
	shown := regexp.MustCompile(`<code class="secret">([^<]+)</code>`).FindStringSubmatch(body)
	acc, _ = st.ClientByID(ctx, acc.ID)
	if shown == nil || !store.CheckPassword(acc.PasswordHash, shown[1]) {
		t.Errorf("new password: %v", shown)
	}
	boss.post(alicePage, alicePage+"/espace/"+access.ID+"/retirer", url.Values{})
	if a, _ := st.ClientAccess(ctx, access.ID); a.RevokedAt == nil {
		t.Error("access not removed")
	}
}

// What the forms answer exists in English too.
func TestPortalAnswersInEnglish(t *testing.T) {
	n := 0
	for file, pattern := range map[string]string{
		"portal.go":           `(?:Title: |Lines: +\[\]string\{|refuse\(|errors\.New\()"([^"]+[^": ])"`,
		"../tenant/store.go":  `Err(?:Member|Invited|TooMany) += errors\.New\("([^"]+)"`,
		"../tenant/access.go": `errors\.New\("((?:Titre|Thème|Affichage|Contact|Adresse|Facturation|Nom court|Nom affiché|Identifiant)[^"]+)"`,
	} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(string(src), -1) {
			n++
			if portalEN[m[1]] == "" && catalogs["en"].text(m[1]) == m[1] {
				t.Errorf("%s: no English for %q", file, m[1])
			}
		}
	}
	if n < 22 {
		t.Errorf("only %d texts found", n)
	}
}

// The address of a panel, given in the console, reaches the customers.
func TestPortalPanels(t *testing.T) {
	_, st, _, h := liveServer(t)
	ctx := context.Background()
	boss := &browser{t: t, h: h}
	boss.login("keny", testPassword)
	_, body := boss.get(portalSet)
	field := regexp.MustCompile(`name="(panel:[^"]+)"`).FindStringSubmatch(body)
	if field == nil {
		t.Fatal("no panel in the form")
	}
	boss.post(portalSet, portalSet, url.Values{field[1]: {"https://panel.example.com/"}, "panel:unknown:x": {"https://x.example.com"}})
	set, err := st.PortalSettings(ctx)
	if err != nil || len(set.Panels) != 1 || "panel:"+set.Panels[0].Source != field[1] || set.Panels[0].URL != "https://panel.example.com" {
		t.Fatalf("panels: %+v, %v", set.Panels, err)
	}
	if _, body = boss.get(portalSet); !strings.Contains(body, `value="https://panel.example.com"`) {
		t.Error("the form lost the address")
	}
	boss.post(portalSet, portalSet, url.Values{field[1]: {""}})
	if set, _ = st.PortalSettings(ctx); len(set.Panels) != 0 {
		t.Errorf("emptied: %+v", set.Panels)
	}
}

func TestPortalMail(t *testing.T) {
	s, st, _, h := liveServer(t)
	s.PortalBox = &secret.Box{Env: strings.Repeat("p", 40)}
	srv := mailertest.New()
	defer srv.Close()
	ctx := context.Background()
	boss := &browser{t: t, h: h}
	boss.login("keny", testPassword)
	if err := st.SavePortalSettings(ctx, tenant.Settings{Open: true, PublicURL: "https://clients.example.com"}); err != nil {
		t.Fatal(err)
	}
	form := func(k, v string) url.Values {
		f := url.Values{"server": {srv.Addr}, "from": {"aide@example.com"}, "to": {"me@example.com"}}
		if k != "" {
			f.Set(k, v)
		}
		return f
	}
	for name, f := range map[string]url.Values{"server": form("server", "smtp.example.com"), "from": form("from", "x"), "to": form("to", ""), "name without a password": form("username", "u")} {
		if res, _ := boss.post(portalSet, portalSet+"/mail", f); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	srv.Refuse(true)
	boss.post(portalSet, portalSet+"/mail", form("", ""))
	if set, _ := st.PortalSettings(ctx); set.Mail != nil {
		t.Error("saved though the test did not leave")
	}
	srv.Refuse(false)
	boss.post(portalSet, portalSet+"/mail", form("", ""))
	if set, err := st.PortalSettings(ctx); err != nil || set.Mail == nil || set.Mail.Server != srv.Addr || !strings.Contains(<-srv.Got, "To: me@example.com") {
		t.Fatalf("settings: %+v, %v", set, err)
	}
	boss.post(portalSet, portalSet, url.Values{"title": {"T"}, "public_url": {"https://clients.example.com"}}) // the other form keeps it
	boss.post(alicePage, alicePage+"/espace/inviter", url.Values{})
	if mail := <-srv.Got; !strings.Contains(mail, "To: alice@example.net") || !strings.Contains(mail, "https://clients.example.com/invitation/") {
		t.Errorf("invitation: %s", mail)
	}
	if _, body := boss.get(alicePage); !strings.Contains(body, "Invitation envoyée au client par e-mail") {
		t.Error("the page does not say it was sent")
	}
	boss.post(portalSet, portalSet+"/mail/retirer", url.Values{})
	if set, _ := st.PortalSettings(ctx); set.Mail != nil {
		t.Error("still there")
	}
}
