package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/netguard"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

var netTokenRe = regexp.MustCompile(`cairnn_[0-9a-f]{8}_[A-Za-z0-9_-]{43}`)

const (
	uuidAlice = "1a7ce997-259b-452e-8b4e-cecc464142ca" // server 11, node 1
	uuidBob   = "5d2f4e1b-8c3a-4b2d-9e1f-0a1b2c3d4e5f" // server 12, node 1
	uuidBob2  = "c0ffee00-1234-4abc-8def-0123456789ab" // server 15, node 1
)

// bobHasTwo makes sure of the link of bob-creative, only probable before.
func bobHasTwo(t *testing.T, st *memory.Store, change func(*core.Inventory)) {
	t.Helper()
	inv := demoInventory()
	inv.CollectedAt = demoNow.Add(time.Duration(netRounds) * time.Second)
	netRounds++
	inv.Links[3].Method = core.LinkExternalID
	if change != nil {
		change(inv)
	}
	if err := st.SaveInventory(t.Context(), inv); err != nil {
		t.Fatal(err)
	}
}

var netRounds int // each inventory is newer than the one before

func askPlan(t *testing.T, h http.Handler, token, body string) (int, []netguard.Link) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://cairn.test"+netguard.Path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var p struct{ Links []netguard.Link }
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || p.Links == nil {
			t.Fatalf("plan: %v %s", err, rec.Body)
		}
	}
	return rec.Code, p.Links
}

func TestNetguard(t *testing.T) {
	s, st := demoServer(t)
	now := demoNow
	s.Now = func() time.Time { return now }
	c := &usageChannel{}
	s.Alerts = &alert.Monitor{Notifiers: []alert.Notifier{c}, Now: s.Now}
	bobHasTwo(t, st, nil)
	h := handler(t, s)
	b := loginAs(t, st, h, "tech", store.RoleTech)
	node, other := demoInventory().Nodes[0].Ref, demoInventory().Nodes[1].Ref
	const alice, bob, bob2, chloe = "pterodactyl:eu:11", "pterodactyl:eu:12", "pterodactyl:eu:15", "pterodactyl:eu:13"

	create := func(ref string, want int) string {
		t.Helper()
		if res, _ := b.post(netguardPath, netguardPath+"/nodes", url.Values{"node": {ref}}); res.StatusCode != want {
			t.Fatalf("%s: %d, want %d", ref, res.StatusCode, want)
		}
		_, page := b.get(netguardPath)
		return netTokenRe.FindString(page)
	}
	create("proxmox:pve:pve1", http.StatusUnprocessableEntity) // no server there
	token, token2 := create(node.String(), http.StatusSeeOther), create(other.String(), http.StatusSeeOther)
	if token == "" || token2 == "" {
		t.Fatal("no token shown")
	}
	if _, page := b.get(netguardPath); netTokenRe.MatchString(page) || !strings.Contains(page, "En attente") {
		t.Error("token shown twice, or no state")
	}
	bobOptions := regexp.MustCompile(`<optgroup label="([^"]*)"`).FindAllStringSubmatch(second(b.get(netguardPath)), -1)
	if len(bobOptions) != 2 || bobOptions[0][1] != "Bob Leroy · eu1" { // once in each list
		t.Errorf("servers offered: %v", bobOptions)
	}

	// Only a certain owner, the same, on one node.
	link := func(from, to, port, protocol string, want int) {
		t.Helper()
		res, _ := b.post(netguardPath, netguardPath+"/liens", url.Values{"from": {from}, "to": {to}, "port": {port}, "protocol": {protocol}})
		if res.StatusCode != want {
			t.Errorf("%s to %s, port %s %s: %d, want %d", from, to, port, protocol, res.StatusCode, want)
		}
	}
	const no = http.StatusUnprocessableEntity
	link(alice, bob, "25565", "tcp", no)
	link(bob, alice, "25565", "tcp", no)
	link(bob, chloe, "25565", "tcp", no)
	link(bob, bob, "25565", "tcp", no)
	link(bob, "pterodactyl:eu:404", "25565", "tcp", no)
	link(bob, bob2, "0", "tcp", no)
	link(bob, bob2, "65536", "tcp", no)
	link(bob, bob2, "25565", "icmp", no)
	link(bob, bob2, "25565", "tcp", http.StatusSeeOther)
	link(bob, bob2, "25565", "tcp", http.StatusConflict)

	plan := func(token string, want ...netguard.Link) {
		t.Helper()
		now = now.Add(netguard.SyncEvery)
		if code, got := askPlan(t, h, token, `{}`); code != http.StatusOK || !slices.Equal(got, want) {
			t.Errorf("%d %v, want %v", code, got, want)
		}
	}
	open := netguard.Link{From: uuidBob, To: uuidBob2, Port: 25565, Protocol: "tcp"}
	plan(token, open)
	plan(token2) // a node only knows its own

	// The owner is looked at again each time.
	bobHasTwo(t, st, func(inv *core.Inventory) { inv.Links[3].Method = core.LinkProbable })
	plan(token)
	if _, page := b.get(netguardPath); !strings.Contains(page, "Rien ne prouve") {
		t.Error("the page does not say why the link has no effect")
	}
	bobHasTwo(t, st, func(inv *core.Inventory) {
		inv.Links[3].Service, inv.Links[0].Service = inv.Links[0].Service, inv.Links[3].Service
	}) // the server is Alice's now
	plan(token)
	bobHasTwo(t, st, func(inv *core.Inventory) { inv.Servers[4].NodeID = "2" })
	plan(token)
	plan(token2)
	bobHasTwo(t, st, nil)
	plan(token, open)

	// A system that does not answer proves nothing: the link stays as it was.
	outage := func(inv *core.Inventory) {
		inv.Sources[0].OK, inv.Services, inv.Customers, inv.Links = false, nil, nil, nil
	}
	bobHasTwo(t, st, outage)
	plan(token, open)
	if _, page := b.get(netguardPath); !strings.Contains(page, "reste comme il était") {
		t.Error("the page does not tell the outage")
	}
	s.netHeld.Clear() // the console restarts meanwhile
	now = now.Add(netguard.SyncEvery)
	if code, _ := askPlan(t, h, token, `{}`); code != http.StatusServiceUnavailable {
		t.Errorf("a plan nobody can be sure of: %d", code)
	}
	bobHasTwo(t, st, nil)
	plan(token, open)

	// What the guard says is shown, with the names of the servers.
	report := `{"version":"1.2.3","enforce":true,"at":"` + now.Format(time.RFC3339) + `","containers":3,"refused":[{"from":"` + uuidAlice + `","to":"` + uuidBob + `","port":7,"protocol":"tcp"},{"from":"<b>x","to":"","port":22,"protocol":"tcp"}]}`
	now = now.Add(netguard.SyncEvery)
	if code, _ := askPlan(t, h, token, report); code != http.StatusOK {
		t.Fatal(code)
	}
	_, page := b.get(netguardPath)
	for _, want := range []string{"Bloque", "survie-alice → bob-modded, port 7", "&lt;b&gt;x → la machine elle-même, port 22", "1.2.3"} {
		if !strings.Contains(tagRe.ReplaceAllString(page, ""), want) {
			t.Errorf("%q missing", want)
		}
	}

	// Then it stops.
	current := map[string]string{}
	now = now.Add(netguard.Silent + time.Hour)
	s.listening = now
	if active, ok := s.netguardAlerts(t.Context(), current); !ok || len(active) != 2 || len(current) != 0 {
		t.Errorf("told by a console that just started: %v %v", active, current)
	}
	s.listening = demoNow
	if s.netguardAlerts(t.Context(), current); len(current) != 2 {
		t.Errorf("silence not told: %v", current)
	}
	s.AlertUsage(t.Context())
	if len(c.got) == 0 || !strings.Contains(c.got[0].Text(), "ne répond plus") {
		t.Errorf("%+v", c.got)
	}

	// Neither token opens the door of the other kind, and a revoked one none.
	api, rec, _ := store.NewToken("x", []string{store.ScopeInfra}, "t", now, 0)
	if err := st.CreateToken(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	for _, bad := range []string{"", api, token[:len(token)-1] + "!", strings.Replace(token, "cairnn_", "cairna_", 1), "cairnn_00000000_" + strings.Repeat("a", 43)} {
		if code, _ := askPlan(t, h, bad, `{}`); code != http.StatusUnauthorized {
			t.Errorf("token %q: %d", bad, code)
		}
	}
	if code := sendReport(t, h, token, `{}`); code != http.StatusUnauthorized {
		t.Errorf("taken for an agent: %d", code)
	}
	if code, _ := askPlan(t, h, token, `{`); code != http.StatusBadRequest {
		t.Errorf("half a report: %d", code)
	}
	links, _ := st.NetLinks(t.Context())
	nodes, _ := st.NetNodes(t.Context())
	ro := loginAs(t, st, h, "chef", store.RoleCEO)
	if _, page := ro.get(netguardPath); strings.Contains(page, "Créer son jeton") || strings.Contains(page, "Retirer") {
		t.Error("the forms show without the right")
	}
	for _, path := range []string{"/nodes", "/liens", "/liens/" + links[0].ID + "/retirer", "/nodes/" + nodes[0].ID + "/revoquer"} {
		if res, _ := ro.post("/compte", netguardPath+path, url.Values{}); res.StatusCode != http.StatusForbidden {
			t.Errorf("%s without the right: %d", path, res.StatusCode)
		}
	}
	if res, _ := b.post(netguardPath, netguardPath+"/liens/"+links[0].ID+"/retirer", url.Values{}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("remove: %d", res.StatusCode)
	}
	plan(token)
	if res, _ := b.post(netguardPath, netguardPath+"/nodes/"+nodes[0].ID+"/revoquer", url.Values{}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("revoke: %d", res.StatusCode)
	}
	if code, _ := askPlan(t, h, token, `{}`); code != http.StatusUnauthorized {
		t.Errorf("revoked: %d", code)
	}
}

// The links an extension asked for hold while it may ask.
func TestNetguardExtension(t *testing.T) {
	s, st := demoServer(t)
	bobHasTwo(t, st, nil)
	ctx, k := t.Context(), linker{s, st}
	e, err := st.SaveExtension(ctx, store.Extension{ID: "org.exemple.x", Granted: []string{extension.PermServerLink}})
	if err != nil {
		t.Fatal(err)
	}
	_, n, err := store.NewNetNode(ref("pterodactyl", "eu", "1"), "eu1", "t", demoNow)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateNetNode(ctx, n); err != nil {
		t.Fatal(err)
	}
	ask := func(from, to string) protocol.ServerLink {
		t.Helper()
		l := store.NewNetLink(ref("pterodactyl", "eu", from), ref("pterodactyl", "eu", to), 25565, "tcp", "extension:"+e.ID, demoNow)
		l.Extension = e.ID
		got, err := k.Link(ctx, l)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := ask("12", "15"); got.State != protocol.LinkFree {
		t.Errorf("a node that only watches: %+v", got)
	}
	if err := st.SaveNetReport(ctx, n.ID, netguard.Report{Enforce: true, At: demoNow}, demoNow); err != nil {
		t.Fatal(err)
	}
	if got := ask("12", "15"); got.State != protocol.LinkOpen {
		t.Errorf("%+v", got)
	}
	for to, why := range map[string]string{"11": netOwner, "13": netMachine, "404": netGone} {
		if got := ask("12", to); got.State != protocol.LinkClosed || got.Why != why {
			t.Errorf("to %s: %+v, want %s", to, got, why)
		}
	}
	list, _ := st.NetLinks(ctx)
	if len(list) != 1 {
		t.Fatalf("what cannot be was kept: %+v", list)
	}
	held := func(want int) {
		t.Helper()
		if got, err := s.netLinksHeld(ctx, st); err != nil || len(got) != want {
			t.Errorf("%d held, want %d (%v)", len(got), want, err)
		}
	}
	held(1)
	e.RevokedAt = &demoNow
	if e, err = st.SaveExtension(ctx, e); err != nil {
		t.Fatal(err)
	}
	held(0)
	e.RevokedAt, e.Granted = nil, nil
	if e, err = st.SaveExtension(ctx, e); err != nil {
		t.Fatal(err)
	}
	held(0)
	if err := k.Unlink(ctx, list[0]); err != nil {
		t.Fatal(err)
	}
	if err := k.Unlink(ctx, list[0]); err != nil {
		t.Errorf("twice: %v", err)
	}
	if got, err := k.Links(ctx, e.ID); err != nil || len(got) != 0 {
		t.Errorf("%v %v", got, err)
	}

	// Uninstalled, nothing of it stays.
	e.Granted = []string{extension.PermServerLink}
	if _, err := st.SaveExtension(ctx, e); err != nil {
		t.Fatal(err)
	}
	ask("12", "15")
	if err := st.CreateNetLink(ctx, store.NewNetLink(ref("pterodactyl", "eu", "12"), ref("pterodactyl", "eu", "15"), 25565, "tcp", "keny", demoNow)); err != nil {
		t.Errorf("the same link, by hand: %v", err)
	}
	a := &extension.Admin{Store: st, Dir: t.TempDir()}
	if err := a.Uninstall(ctx, "t", e.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := st.NetLinks(ctx); len(list) != 1 || list[0].Extension != "" {
		t.Errorf("%+v", list)
	}
}

func second(_ *http.Response, body string) string { return body }

// The program of the node and the console together.
func TestNetguardSync(t *testing.T) {
	s, st := demoServer(t)
	bobHasTwo(t, st, nil)
	srv := httptest.NewServer(handler(t, s))
	defer srv.Close()
	token, n, err := store.NewNetNode(demoInventory().Nodes[0].Ref, "eu1", "t", demoNow)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateNetNode(t.Context(), n); err != nil {
		t.Fatal(err)
	}
	l := store.NewNetLink(ref("pterodactyl", "eu", "12"), ref("pterodactyl", "eu", "15"), 25565, "tcp", "t", demoNow)
	if err := st.CreateNetLink(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	y, err := netguard.NewSyncer(srv.URL, token, "", "test")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	y.PlanFile, y.StatusFile = filepath.Join(dir, "plan.json"), filepath.Join(dir, "status.json")
	if err := y.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(y.PlanFile)
	if err != nil || !strings.Contains(string(raw), uuidBob2) {
		t.Errorf("%s %v", raw, err)
	}
	list, _ := st.NetNodes(t.Context())
	if len(list) != 1 || list[0].Report.Version != "test" || list[0].Report.Error == "" {
		t.Errorf("%+v", list)
	}

	// Revoked, it keeps what it has.
	if err := st.RevokeNetNode(t.Context(), n.ID, demoNow); err != nil {
		t.Fatal(err)
	}
	if err := y.Sync(t.Context()); err == nil || !strings.Contains(err.Error(), "refuses this token") {
		t.Errorf("%v", err)
	}
	if after, _ := os.ReadFile(y.PlanFile); string(after) != string(raw) {
		t.Errorf("the plan changed: %s", after)
	}
}

// demoNetguard gives Bob a proxy, and a guard to the node of his servers.
func demoNetguard(t *testing.T, st *memory.Store, inv *core.Inventory, now time.Time) {
	t.Helper()
	proxy, main := ref("pterodactyl", "eu", "16"), ref("pterodactyl", "eu", "12")
	service := ref("clientxcms", "main", "116")
	const id = "7b1d9c52-3e4f-4a6b-8c7d-9e0f1a2b3c4d"
	inv.Servers = append(inv.Servers, core.Server{Ref: proxy, UUID: id, Name: "bob-proxy", ExternalID: "116", OwnerEmail: "bob@example.net", NodeID: "1"})
	inv.Services = append(inv.Services, core.Service{Ref: service, CustomerEmail: "bob@example.net", Product: "Minecraft 1 Go", Name: "bob-proxy", Status: core.StatusActive, DueDate: now.AddDate(0, 0, 20), PanelType: "pterodactyl", ServerHint: "16"})
	inv.Links = append(inv.Links, core.Link{Service: service, Server: proxy, Method: core.LinkExternalID})
	ctx := t.Context()
	_, n, err := store.NewNetNode(ref("pterodactyl", "eu", "1"), "eu1", "keny", now.AddDate(0, 0, -3))
	if err != nil {
		t.Fatal(err)
	}
	rep := netguard.Report{Version: "dev", At: now.UTC(), Containers: 4, Pairs: 1, Refused: []netguard.Refusal{
		{From: uuidAlice, To: uuidBob, Port: 25565, Protocol: "tcp"}, {From: uuidAlice, Port: 8080, Protocol: "tcp"}}}
	for _, err := range []error{
		st.CreateNetNode(ctx, n), st.SaveNetReport(ctx, n.ID, rep, now.UTC()),
		st.CreateNetLink(ctx, store.NewNetLink(proxy, main, 25565, "tcp", "keny", now)),
		st.CreateNetLink(ctx, store.NewNetLink(proxy, ref("pterodactyl", "eu", "15"), 25566, "tcp", "keny", now)),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
}
