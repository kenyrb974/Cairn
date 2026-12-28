package portal

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// An extension puts the form of Cairn in its page: only the request keeps
// what is typed there, sealed.
func TestRequestFromAPage(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	mine, customer := serviceID("100"), ref("clientxcms", "1").String()
	save := func(service string) {
		b.must(b.st.SavePortalPage(ctx, tenant.Page{Extension: statsID, Customer: customer, Label: "Migration", At: b.now(), Shared: true, Forms: true,
			Views: same(protocol.View{Blocks: []protocol.Block{{Type: "text", Text: "page-commune"}, {Type: protocol.BlockTransferRequest, Service: service}}})}))
	}
	save(mine)
	const page, mark = "/pages/" + statsID, `name="ssh_key"`
	alice := b.as("alice")
	if _, body, _ := alice.get(page); strings.Contains(body, mark) || !strings.Contains(body, "page-commune") {
		t.Error("shown though the hoster does not allow requests")
	}
	set, _ := b.st.PortalSettings(ctx)
	set.Requests = true
	b.must(b.st.SavePortalSettings(ctx, set))

	helper := b.member("helper", tenant.Rights{AllServices: true, Sections: []string{tenant.SeePage(statsID), tenant.SendPage(statsID)}})
	if _, body, _ := helper.get(page); strings.Contains(body, mark) || !strings.Contains(body, "page-commune") {
		t.Error("shown to a collaborator")
	}
	form := url.Values{"extension": {statsID}, "page": {""}, "service": {mine}, "address": {"https://panel.example.net/server/9f8e7d6c"}, "key": {"s3cr.t"}, "note": {"Merci"}, "agree": {"1"}}
	if code, _, _ := helper.post("/demandes", form); code != 403 && code != 404 {
		t.Errorf("sent by a collaborator: %d", code)
	}
	for _, other := range []string{serviceID("200"), serviceID("101"), "gone"} { // Bob's, one without a server, none
		save(other)
		if _, body, _ := alice.get(page); strings.Contains(body, mark) {
			t.Errorf("shown for %s", other)
		}
		if code, body, _ := alice.post("/demandes", form); code != 409 || strings.Contains(body, "s3cr.t") {
			t.Errorf("the page asks for something else: %d", code)
		}
	}
	if list, _ := b.st.RequestsOfCustomer(ctx, customer); len(list) != 0 {
		t.Fatalf("%+v", list)
	}

	save(mine)
	_, body, _ := alice.get(page)
	contains(t, "page", body, mark, `action="/demandes"`, `name="service" value="`+mine+`"`, "Cette page ne lit pas")
	lacks(t, "page", body, "<select name=\"service\"")
	wrong := cloned(form)
	wrong.Set("agree", "")
	code, body, _ := alice.post("/demandes", wrong)
	contains(t, "refused", body, "page-commune", "Cochez la case", "Merci", mark)
	if lacks(t, "refused", body, "s3cr.t", "9f8e7d6c"); code != 422 {
		t.Errorf("refused: %d", code)
	}
	code, body, to := alice.post("/demandes", form)
	if code != 200 && code != 303 {
		t.Errorf("sent: %d %s", code, to)
	}
	_, body, _ = alice.get(page)
	contains(t, "sent", body, "Votre accès est arrivé")
	lacks(t, "sent", body, mark)
	alice.post("/demandes", form) // twice
	list, _ := b.st.RequestsOfCustomer(ctx, customer)
	if len(list) != 1 || !secret.Sealed(list[0].Access) || list[0].Service != ref("clientxcms", "100").String() {
		t.Fatalf("%+v", list)
	}

	// Nothing for the extension: no form, and no secret in what it is told of.
	if e, err := b.st.TakeEntry(ctx, false, b.now()); err == nil {
		t.Errorf("a form was left for the extension: %+v", e)
	}
	pages, _ := b.st.PortalPages(ctx, customer)
	audit, _ := b.st.ListAudit(ctx, store.AuditFilter{Limit: 100})
	raw, _ := json.Marshal([]any{pages, audit})
	if s := string(raw); strings.Contains(s, "s3cr.t") || strings.Contains(s, "9f8e7d6c") || !strings.Contains(s, "page de l'extension "+statsID) {
		t.Errorf("audit or page: %s", s)
	}
	// The copy of a backup does not hide it.
	alice.post("/demandes/"+list[0].ID+"/annuler", nil)
	b.must(tenant.SendRequest(ctx, b.st, tenant.Request{ID: "bk", Customer: customer, Service: list[0].Service, Backup: "x"}, b.now()))
	if _, body, _ := alice.get(page); !strings.Contains(body, mark) {
		t.Error("not shown again once cancelled")
	}
}
