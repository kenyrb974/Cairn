package portal

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

const statsID = "org.exemple.stats"

func same(v protocol.View) map[string]protocol.View {
	return map[string]protocol.View{"fr": v, "en": v}
}

// sharedPage: a page of Alice for her collaborators, and one for her alone.
func (b *bench) sharedPage() {
	b.Helper()
	form := func(button string) protocol.Block {
		return protocol.Block{Type: "form", Form: &protocol.Form{Name: "order", Button: button, Fields: []protocol.Field{{Name: "size", Label: "Taille", Type: "number"}}}}
	}
	links := protocol.Block{Type: "links", Links: []protocol.Link{{Label: "vers-factures", Path: "bills"}, {Label: "vers-demandes", Portal: protocol.PlaceRequests},
		{Label: "vers-sauvegardes", Portal: protocol.PlaceBackups}, {Label: "vers-service", Portal: protocol.PlaceServices, Service: serviceID("100")},
		{Label: "vers-celui-de-bob", Portal: protocol.PlaceServices, Service: serviceID("200")}, {Label: "vers-compte", Portal: protocol.PlaceAccount}}}
	b.must(b.st.SavePortalPage(context.Background(), tenant.Page{Extension: statsID, Customer: ref("clientxcms", "1").String(), Label: "Mes chiffres", At: b.now(), Shared: true, Forms: true,
		Views: same(protocol.View{Blocks: []protocol.Block{{Type: "text", Text: "page-commune"}, form("commander"), links, {Type: "code", Title: "velocity.toml", Text: "a = \"<b>\"\n  c = 1"}}}),
		More: []tenant.SubPage{{Path: "bills", Label: "Factures", OwnerOnly: true, Views: same(protocol.View{Blocks: []protocol.Block{{Type: "text", Text: "page-reservee"}}})},
			{Path: "bills/old", Under: "bills", Label: "Anciennes", Views: same(protocol.View{Blocks: []protocol.Block{{Type: "text", Text: "page-reservee"}}})}},
		Home: &tenant.SubPage{Label: "Bloc", Views: same(protocol.View{Blocks: []protocol.Block{{Type: "text", Text: "bloc-commun"}}})}}))
}

func (b *bench) member(name string, r tenant.Rights) *visitor {
	b.Helper()
	ctx := context.Background()
	b.must(b.st.CreateClient(ctx, tenant.Account{ID: name, Email: name + "@example.org", Name: name, PasswordHash: passwordHash(b.T), CreatedAt: b.now()}))
	b.must(b.st.CreateClientAccess(ctx, tenant.Access{ID: "access-" + name, Account: name, Customer: ref("clientxcms", "1").String(), Parent: "access-alice", Rights: r, CreatedAt: b.now()}))
	v := b.visitor()
	v.login(name+"@example.org", password)
	return v
}

func TestSharedPages(t *testing.T) {
	b := newBench(t)
	b.srv.patience = 10 * time.Millisecond
	b.sharedPage()
	ctx := context.Background()
	set, err := b.st.PortalSettings(ctx)
	b.must(err)
	set.Requests = true
	b.must(b.st.SavePortalSettings(ctx, set))
	page := "/pages/" + statsID
	see, send := tenant.SeePage(statsID), tenant.SendPage(statsID)

	alice := b.as("alice")
	_, body, _ := alice.get(page)
	body = regexp.MustCompile(`<svg.*?</svg>`).ReplaceAllString(body, "") // the icon of a button
	contains(t, "owner", body, "page-commune", "commander", `href="`+page+`/bills"`, `href="/demandes">vers-demandes`, `href="/sauvegardes">vers-sauvegardes`,
		`href="/services/`+serviceID("100")+`">vers-service`, `href="/compte">vers-compte`, "velocity.toml", "a = &#34;&lt;b&gt;&#34;\n  c = 1</pre>")
	lacks(t, "owner", body, "vers-celui-de-bob")

	reads := b.member("reads", tenant.Rights{AllServices: true, Sections: []string{tenant.SecServices, see}})
	_, body, _ = reads.get(page)
	contains(t, "reads", body, "page-commune", "vers-service", "vers-compte")
	lacks(t, "reads", body, "commander", "vers-factures", "vers-demandes", "vers-sauvegardes", "Factures")
	if code, body, _ := reads.get(page + "/bills"); code != 404 || strings.Contains(body, "page-reservee") {
		t.Errorf("page of the owner: %d", code)
	}
	if code, body, _ := reads.get(page + "/bills/old"); code != 404 || strings.Contains(body, "page-reservee") {
		t.Errorf("a tab of it: %d", code)
	}
	_, body, _ = reads.get("/")
	contains(t, "home", body, "bloc-commun", `href="`+page+`"`)

	order := func(v *visitor, body string) (int, string) {
		version := ""
		if i := strings.Index(body, `name="version" value="`); i >= 0 {
			version = body[i+22:][:16]
		}
		code, body, _ := v.post(page, url.Values{"formulaire": {"order"}, "version": {version}, "champ.size": {"3"}})
		return code, body
	}
	_, whole, _ := alice.get(page)
	if code, _ := order(reads, whole); code != 409 {
		t.Errorf("a form they do not have: %d", code)
	}
	sends := b.member("sends", tenant.Rights{AllServices: true, Sections: []string{see, send}})
	_, body, _ = sends.get(page)
	contains(t, "sends", body, "commander")
	lacks(t, "sends", body, "vers-service", "vers-factures")
	if code, body := order(sends, body); code != 200 {
		t.Errorf("sends: %d %s", code, body)
	}
	e, err := b.st.TakeEntry(ctx, false, b.now())
	b.must(err)
	if e.Account != "sends" || e.Access != "access-sends" || e.Values["size"] != "3" {
		t.Errorf("left: %+v", e)
	}
	// The answer is for them and the owner.
	e.State, e.Written, e.Message = tenant.EntryDone, true, "reponse-privee"
	b.must(b.st.EndEntry(ctx, e))
	for who, v := range map[string]*visitor{"alice": alice, "sends": sends, "reads": reads} {
		_, body, _ := v.get(page + "?envoi=" + e.ID)
		if strings.Contains(body, "reponse-privee") != (who != "reads") {
			t.Errorf("answer for %s", who)
		}
	}

	some := b.member("some", tenant.Rights{Services: []string{ref("clientxcms", "100").String()}, Sections: []string{tenant.SecServices, see, send}})
	none := b.member("none", tenant.Rights{AllServices: true, Sections: tenant.Sections})
	for who, v := range map[string]*visitor{"some services": some, "no right": none, "Bob": b.as("bob")} {
		if code, body, _ := v.get(page); code != 404 || strings.Contains(body, "page-commune") {
			t.Errorf("%s: %d", who, code)
		}
		_, body, _ := v.get("/")
		lacks(t, who, body, "bloc-commun", page)
	}

	// Through the API, with a token of their own.
	_, body, _ = none.get("/compte")
	lacks(t, "no page", body, `value="pages"`)
	token, _ := b.token(reads, tenant.SecPages)
	code, body := b.api(token, "/pages/"+statsID)
	contains(t, "api", body, "page-commune", `"portal":"services"`)
	lacks(t, "api", body, "commander", "page-reservee", "vers-demandes")
	if code != 200 {
		t.Errorf("api: %d", code)
	}
	if code, _ := b.api(token, "/pages/"+statsID+"?path=bills"); code != 404 {
		t.Errorf("api, page of the owner: %d", code)
	}
	if code, _ := b.api(token, "/actions/"+e.ID); code != 404 {
		t.Errorf("api, form of someone else: %d", code)
	}
	if code, _ := b.call("POST", token, "/pages/"+statsID+"/forms/order", `{"version":"x","values":{}}`); code != 404 {
		t.Errorf("api, form: %d", code)
	}
	// Taken back, at once, for the token too.
	b.must(b.st.SetClientAccessRights(ctx, "access-reads", tenant.Rights{AllServices: true, Sections: []string{tenant.SecServices}}, nil))
	if code, _, _ := reads.get(page); code != 404 {
		t.Errorf("taken back: %d", code)
	}
	if code, _ := b.api(token, "/pages/"+statsID); code == 200 {
		t.Error("api, taken back")
	}
}

func TestGivingPages(t *testing.T) {
	b := newBench(t)
	alice := b.as("alice")
	_, body, _ := alice.get("/collaborateurs")
	lacks(t, "nothing to give", body, "page:", "entre guillemets")
	b.sharedPage()
	see, send := tenant.SeePage(statsID), tenant.SendPage(statsID)
	_, body, _ = alice.get("/collaborateurs")
	contains(t, "choices", body, `value="`+see+`"`, `value="`+send+`"`, "Page « Mes chiffres » : envoyer ses formulaires", "entre guillemets")

	invite := func(f url.Values) string {
		f.Set("email", "dan@example.org")
		_, body, _ := alice.post("/collaborateurs", f)
		return body
	}
	contains(t, "some services", invite(url.Values{"scope": {"some"}, "service": {serviceID("100")}, "section": {see}}), "montrent tous vos services")
	contains(t, "unknown page", invite(url.Values{"scope": {"all"}, "section": {tenant.SeePage("org.exemple.other")}}), "choix inconnu")
	contains(t, "given", invite(url.Values{"scope": {"all"}, "section": {send}}), "Invitation prête", "Page « Mes chiffres »<span")
	list, err := b.st.InvitesToCustomer(context.Background(), ref("clientxcms", "1").String())
	b.must(err)
	if len(list) != 1 || !list[0].Sees(statsID) || !list[0].Sends(statsID) {
		t.Fatalf("%+v", list)
	}

	// The page is not there now: what was given stays, and can be taken back.
	b.member("dora", tenant.Rights{AllServices: true, Sections: []string{see}})
	b.must(b.st.PrunePortalPages(context.Background(), nil, b.now()))
	_, body, _ = alice.get("/collaborateurs/access-dora")
	contains(t, "kept", body, fmt.Sprintf(`value="%s" checked`, see), "Page « org.exemple.stats »")
	alice.post("/collaborateurs/access-dora", url.Values{"scope": {"all"}, "section": {see, tenant.SecServices}})
	if a, _ := b.st.ClientAccess(context.Background(), "access-dora"); !a.Sees(statsID) || !a.Can(tenant.SecServices) {
		t.Errorf("%+v", a)
	}
	alice.get("/langue/en")
	_, body, _ = alice.get("/collaborateurs/access-dora")
	contains(t, "english", body, "“org.exemple.stats” page", "A page in quotation marks")
}

func (b *bench) tell(key, title string, edit func(*tenant.Notice)) {
	b.Helper()
	hers := ref("clientxcms", "1").String()
	n := tenant.Notice{ID: tenant.NoticeID(statsID, hers, key), Extension: statsID, Customer: hers, Title: map[string]string{"fr": title, "en": title + " (en)"},
		Body: map[string]string{"fr": "détail", "en": "detail"}, Tone: "ok", At: b.now(), ExpiresAt: b.now().Add(tenant.NoticeTTL)}
	if edit != nil {
		edit(&n)
	}
	_, err := b.st.AddPortalNotice(context.Background(), n)
	b.must(err)
}

func TestExtensionNotices(t *testing.T) {
	b := newBench(t)
	p := b.withApp()
	srv := b.withMail()
	ctx := context.Background()
	alice, bob := b.as("alice"), b.as("bob")

	// Nobody is asked about pages they do not have.
	_, body, _ := alice.get("/compte")
	lacks(t, "no page", body, "pages supplémentaires")
	b.sharedPage()
	_, body, _ = alice.get("/compte")
	contains(t, "a page", body, "Nouvelles des pages supplémentaires")
	_, body, _ = bob.get("/compte")
	lacks(t, "Bob", body, "Nouvelles des pages supplémentaires")

	alice.post("/compte/mail", url.Values{"kind": {tenant.MailPages}})
	hers, his := p.phone(t, "alice"), p.phone(t, "bob")
	alice.post(appPath, hers.form())
	bob.post(appPath, his.form())
	p.next(t)
	p.next(t)

	b.tell("one", "Copie finie", func(n *tenant.Notice) { n.Link = &protocol.Link{Portal: protocol.PlaceBackups} })
	b.tell("two", "Facture prête", func(n *tenant.Notice) { n.Link = &protocol.Link{Path: "bills"} })
	b.tell("gone", "Service parti", func(n *tenant.Notice) { n.Service = serviceID("200") })
	b.must(b.srv.MailNews(ctx))
	mail := received(t, srv)
	contains(t, "mail", mail, "To: alice@example.net", "Copie finie", "Facture pr")
	lacks(t, "mail", mail, "Service parti")
	b.must(b.srv.MailNews(ctx))
	none(t, "once", srv)
	b.must(b.srv.PushNews(ctx))
	for range 2 {
		if m := p.next(t); m.path != "/alice" || m.Body != "Copie finie\ndétail" && m.Body != "Facture prête\ndétail" ||
			m.URL != "/sauvegardes" && m.URL != "/pages/"+statsID+"/bills" {
			t.Errorf("push: %+v", m)
		}
	}
	b.must(b.srv.PushNews(ctx))
	p.quiet(t, "once")

	_, body, _ = alice.get("/notifications")
	contains(t, "page", body, `href="/sauvegardes">Copie finie`, "Facture prête", "détail")
	lacks(t, "page", body, "Service parti")
	alice.get("/langue/en")
	_, body, _ = alice.get("/notifications")
	contains(t, "english", body, "Copie finie (en)", "detail")
	_, body, _ = bob.get("/notifications")
	lacks(t, "Bob", body, "Copie finie", "Facture prête")

	// A collaborator hears of the pages they open, not of those of the owner.
	reads := b.member("reads", tenant.Rights{AllServices: true, Sections: []string{tenant.SecBackups, tenant.SeePage(statsID)}})
	_, body, _ = reads.get("/notifications")
	contains(t, "reads", body, "Copie finie")
	lacks(t, "reads", body, "Facture prête")
	none2 := b.member("none", tenant.Rights{AllServices: true, Sections: tenant.Sections})
	_, body, _ = none2.get("/notifications")
	lacks(t, "no right", body, "Copie finie", "Facture prête")

	// So does a token: only with the pages.
	plain, _ := b.token(alice, tenant.SecBackups)
	pages, _ := b.token(alice, tenant.SecPages)
	_, body = b.api(plain, "/notifications")
	lacks(t, "token", body, "Copie finie")
	_, body = b.api(pages, "/notifications")
	contains(t, "token with pages", body, "Copie finie", "détail")

	// Declined on the phone.
	alice.post(appPath+"/choix", url.Values{"kind": {tenant.MailServices}})
	b.tell("three", "Encore", nil)
	b.must(b.srv.PushNews(ctx))
	p.quiet(t, "declined")
}
