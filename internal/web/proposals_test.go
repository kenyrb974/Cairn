package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// asking installs, without running it, an extension allowed to propose.
func asking(t *testing.T, s *Server, st *memory.Store) func(id, action, target string) {
	t.Helper()
	s.Extensions = &extension.Admin{Store: st, Dir: t.TempDir(), Version: "0.3.0"}
	raw, err := os.ReadFile("../../examples/cairn-extension-example/cairn-extension.json")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m["id"], m["name"], m["version"] = "org.a.x", "Veilleur <b>", "1.0.0"
	delete(m, "translations") // of the old name
	raw, _ = json.Marshal(m)
	if _, err := st.SaveExtension(t.Context(), store.Extension{ID: "org.a.x", Version: "1.0.0", Enabled: true, Granted: []string{extension.PermPropose},
		Packages: []store.ExtensionPackage{{Version: "1.0.0", Manifest: string(raw)}}}); err != nil {
		t.Fatal(err)
	}
	return func(id, action, target string) {
		t.Helper()
		if err := st.AddProposal(t.Context(), store.Proposal{ID: id, Extension: "org.a.x", Action: action, Target: target, Reason: "because <i>" + id, State: store.ProposalOpen,
			CreatedAt: s.Now(), ExpiresAt: s.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestProposalsFromConsole(t *testing.T) {
	s, st, f, h := liveServer(t)
	compta, ops := &browser{t: t, h: h}, &browser{t: t, h: h}
	compta.login("compta", testPassword)
	ops.login("ops", testPassword)
	add := asking(t, s, st)
	if _, body := ops.get("/"); strings.Contains(body, proposalsPath) {
		t.Error("a menu entry without any request")
	}
	const service, server = "clientxcms:main:101", "pterodactyl:eu:11"
	add("p-suspend", store.ProposeSuspend, service)
	add("p-restart", store.ProposeRestart, server)
	state := func(id string) string {
		p, err := st.ProposalByID(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		return p.State
	}

	// Each one sees what their role may do, and only that.
	_, body := compta.get(proposalsPath)
	if !strings.Contains(body, "p-suspend") || !strings.Contains(body, "Veilleur &lt;b&gt;") || strings.Contains(body, "p-restart") || strings.Contains(body, "<i>") || strings.Contains(body, "Veilleur <b>") {
		t.Errorf("billing: %s", body)
	}
	if _, body = ops.get("/"); !strings.Contains(body, "Une action attend ton accord.") {
		t.Error("the dashboard does not tell")
	}
	if res, _ := compta.post(proposalsPath, proposalsPath+"/p-restart/refuser", url.Values{}); res.StatusCode != http.StatusNotFound || state("p-restart") != store.ProposalOpen {
		t.Errorf("refused without the right: %d", res.StatusCode)
	}

	// The plan names the request; a wrong confirmation keeps it open.
	page := "/facturation/services/" + url.PathEscape(service)
	plan := page + "/suspendre?demande=p-suspend"
	if _, body = compta.get(plan); !strings.Contains(body, "because &lt;i&gt;p-suspend") || !strings.Contains(body, `name="demande" value="p-suspend"`) {
		t.Errorf("plan: %s", body)
	}
	res, _ := compta.post(plan, page+"/suspendre", url.Values{"confirm_service": {"102"}, "demande": {"p-suspend"}})
	if res.Header.Get("Location") != plan || len(f.calls) != 0 || state("p-suspend") != store.ProposalOpen {
		t.Fatalf("wrong confirmation: %q, %v, %s", res.Header.Get("Location"), f.calls, state("p-suspend"))
	}
	// A request does not cover another action, nor another target.
	for _, other := range []string{page + "/reactiver", "/facturation/services/" + url.PathEscape("clientxcms:main:102") + "/suspendre"} {
		if res, _ := compta.post(plan, other, url.Values{"confirm_service": {"101"}, "demande": {"p-suspend"}}); res.Header.Get("Location") != proposalsPath || len(f.calls) != 0 {
			t.Errorf("%s accepted the request: %v", other, f.calls)
		}
	}
	compta.post(plan, page+"/suspendre", url.Values{"confirm_service": {"101"}, "demande": {"p-suspend"}})
	if f.statusOf("101") != core.StatusSuspended || state("p-suspend") != store.ProposalDone {
		t.Fatalf("approved: %v, %s", f.calls, state("p-suspend"))
	}
	if res, _ := compta.get(plan); res.Header.Get("Location") != proposalsPath {
		t.Error("a request already done still opens its plan")
	}
	if _, body = compta.get(proposalsPath); !strings.Contains(body, "Faite") || !strings.Contains(body, "Aucune demande en attente") {
		t.Error("the result is not shown")
	}

	// Refusing does nothing on the systems, once.
	calls := len(f.calls)
	ops.post(proposalsPath, proposalsPath+"/p-restart/refuser", url.Values{})
	if state("p-restart") != store.ProposalRefused || len(f.calls) != calls {
		t.Errorf("refusal: %s, %v", state("p-restart"), f.calls)
	}
	ops.post(proposalsPath, proposalsPath+"/p-restart/refuser", url.Values{})
	if _, body = ops.get(proposalsPath); !strings.Contains(body, "attend plus de réponse") {
		t.Error("refused twice without a word")
	}
}

func TestProposedRestart(t *testing.T) {
	s, st, f, h := liveServer(t)
	s.RestartWatch, s.RestartSettle = 50*time.Millisecond, time.Millisecond
	ops := &browser{t: t, h: h}
	ops.login("ops", testPassword)
	asking(t, s, st)("p1", store.ProposeRestart, "pterodactyl:eu:11")
	page := "/infra/serveurs/" + url.PathEscape("pterodactyl:eu:11") + "/redemarrer"
	state := func() string {
		p, _ := st.ProposalByID(t.Context(), "p1")
		return p.State
	}
	if res, _ := ops.post(proposalsPath, page, url.Values{"confirm": {"12"}, "demande": {"p1"}}); res.Header.Get("Location") != page+"?demande=p1" || state() != store.ProposalOpen {
		t.Errorf("wrong confirmation: %q, %s", res.Header.Get("Location"), state())
	}
	ops.post(proposalsPath, page, url.Values{"confirm": {"11"}, "demande": {"p1"}})
	if len(f.calls) != 1 || state() != store.ProposalDone {
		t.Errorf("restart: %v, %s", f.calls, state())
	}
}

// Turning an extension off, or waiting too long, closes what it asked.
func TestProposalsEnd(t *testing.T) {
	s, st, f, h := liveServer(t)
	add := asking(t, s, st)
	ops := &browser{t: t, h: h}
	ops.login("ops", testPassword)
	const server = "pterodactyl:eu:11"
	add("p1", store.ProposeRestart, server)
	page := "/infra/serveurs/" + url.PathEscape(server) + "/redemarrer"
	if res, _ := ops.get(page + "?demande=p1"); res.StatusCode != http.StatusOK {
		t.Fatalf("open: %d", res.StatusCode)
	}
	closed := func(why string) {
		t.Helper()
		if res, _ := ops.post(proposalsPath, page, url.Values{"confirm": {"11"}, "demande": {"p1"}}); res.Header.Get("Location") != proposalsPath || len(f.calls) != 0 {
			t.Errorf("%s: approved, %v", why, f.calls)
		}
		if _, body := ops.get(proposalsPath); !strings.Contains(body, "Sans réponse, close") {
			t.Errorf("%s: still waiting", why)
		}
	}
	e, _ := st.ExtensionByID(t.Context(), "org.a.x")
	e.Enabled = false
	e, _ = st.SaveExtension(t.Context(), e)
	closed("turned off")
	e.Enabled = true
	if _, err := st.SaveExtension(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	now := s.Now()
	s.Now = func() time.Time { return now.Add(90 * time.Minute) }
	closed("too old")
}

// An administrator lets an extension do without a person: Cairn restarts
// the server the ordinary way, in the name of the extension.
func TestActionsInAdvance(t *testing.T) {
	s, st, f, h := liveServer(t)
	s.RestartWatch, s.RestartSettle = 50*time.Millisecond, time.Millisecond
	asking(t, s, st)
	admin, ops := &browser{t: t, h: h}, &browser{t: t, h: h}
	admin.login("keny", testPassword)
	ops.login("ops", testPassword)
	const page = "/systeme/extensions/org.a.x"
	e, _ := st.ExtensionByID(t.Context(), "org.a.x")
	if _, body := admin.get(page); strings.Contains(body, "sans approbation") {
		t.Error("offered to an extension that cannot see the servers")
	}
	e.Granted = append(e.Granted, extension.PermInfra)
	if _, err := st.SaveExtension(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	if _, body := admin.get(page); !strings.Contains(body, `value="server.restart"`) || strings.Contains(body, `value="server.restart" checked`) || strings.Contains(body, `value="service.suspend"`) {
		t.Error("the choice is not there, or already made")
	}
	auto := func() []string { e, _ := st.ExtensionByID(t.Context(), "org.a.x"); return e.Auto }
	form := url.Values{"action": {store.ProposeRestart}, "par_heure": {"5"}}
	if res, _ := ops.post(proposalsPath, page+"/actions", form); res.StatusCode != http.StatusForbidden || len(auto()) != 0 {
		t.Errorf("by someone else: %d %v", res.StatusCode, auto())
	}
	for _, bad := range []url.Values{{"action": {store.ProposeSuspend}, "par_heure": {"5"}}, {"action": {store.ProposeRestart}, "par_heure": {"1000"}}} {
		if admin.post(page, page+"/actions", bad); len(auto()) != 0 {
			t.Errorf("accepted: %v", bad)
		}
	}
	admin.post(page, page+"/actions", form)
	if got := auto(); len(got) != 1 {
		t.Fatalf("not saved: %v", got)
	}
	if _, body := admin.get(page); !strings.Contains(body, `value="server.restart" checked`) {
		t.Error("the choice is not shown")
	}

	// The private ranges, for an extension that may show them.
	networks := func() []string { e, _ := st.ExtensionByID(t.Context(), "org.a.x"); return e.Networks }
	if _, body := admin.get(page); strings.Contains(body, `name="plages"`) {
		t.Error("ranges offered to an extension that did not ask")
	}
	e, err := st.ExtensionByID(t.Context(), "org.a.x")
	if err != nil {
		t.Fatal(err)
	}
	e.Granted = append(e.Granted, extension.PermPrivate)
	if _, err := st.SaveExtension(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	ranges := url.Values{"plages": {"10.20.0.0/16\r\nfd00::/8"}}
	if res, _ := ops.post(proposalsPath, page+"/plages", ranges); res.StatusCode != http.StatusForbidden || len(networks()) != 0 {
		t.Errorf("ranges by someone else: %d %v", res.StatusCode, networks())
	}
	if admin.post(page, page+"/plages", url.Values{"plages": {"0.0.0.0/0"}}); len(networks()) != 0 {
		t.Errorf("the whole Internet: %v", networks())
	}
	if admin.post(page, page+"/plages", ranges); len(networks()) != 2 {
		t.Errorf("ranges: %v", networks())
	}
	if _, body := admin.get(page); !strings.Contains(body, "10.20.0.0/16\nfd00::/8") {
		t.Error("the ranges are not shown")
	}

	if _, err := s.actFor(t.Context(), store.Proposal{Extension: "org.a.x", Action: store.ProposeSuspend, Target: "clientxcms:main:101"}); err == nil || len(f.calls) != 0 {
		t.Errorf("a suspension: %v", f.calls)
	}
	if _, err := s.actFor(t.Context(), store.Proposal{Extension: "org.a.x", Action: store.ProposeRestart, Target: "pterodactyl:eu:11"}); err != nil || len(f.calls) != 1 {
		t.Errorf("restart: %v %v", err, f.calls)
	} // Sent, but the server never comes back: not told as done.
	f.stuck, f.started = true, map[string]time.Time{}
	if out, err := s.actFor(t.Context(), store.Proposal{Extension: "org.a.x", Action: store.ProposeRestart, Target: "pterodactyl:eu:11"}); err != nil || out.State != store.ProposalUnknown || out.Note == "" {
		t.Errorf("not seen: %+v %v", out, err)
	}

	audit, _ := st.ListAudit(t.Context(), store.AuditFilter{Target: "pterodactyl:eu:11"})
	if len(audit) < 2 || audit[0].Actor != "extension:org.a.x" {
		t.Errorf("audit: %+v", audit)
	}
}

// A long work of an extension is approved from the list, once, by who may
// send its forms.
func TestApprovedWork(t *testing.T) {
	s, st, _, h := liveServer(t)
	s.Jobs = &jobs.Runner{Store: st, Now: s.Now, Logf: t.Logf}
	s.Running = &extension.Supervisor{Store: st, Now: s.Now, Logf: t.Logf}
	s.RegisterJobs()
	asking(t, s, st)
	e, _ := st.ExtensionByID(t.Context(), "org.a.x")
	e.Granted = append(e.Granted, extension.PermInfra, extension.PermJobs)
	if _, err := st.SaveExtension(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	if err := st.AddProposal(t.Context(), store.Proposal{ID: "w", Extension: "org.a.x", Action: store.ProposeJob, Target: "report", Title: "Rapport", Args: `"<i>all"`, Reason: "r",
		Customer: "clientxcms:main:1", State: store.ProposalOpen, CreatedAt: s.Now(), ExpiresAt: s.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	compta, ops := &browser{t: t, h: h}, &browser{t: t, h: h}
	compta.login("compta", testPassword)
	ops.login("ops", testPassword)
	if res, _ := compta.post(proposalsPath, proposalsPath+"/w/approuver", url.Values{}); res.StatusCode != http.StatusNotFound {
		t.Errorf("without the right: %d", res.StatusCode)
	}
	if _, body := ops.get(proposalsPath); !strings.Contains(body, "&lt;i&gt;all") || !strings.Contains(body, "Rapport") || !strings.Contains(body, "/w/approuver") {
		t.Errorf("list: %s", body)
	}
	for range 2 {
		ops.post(proposalsPath, proposalsPath+"/w/approuver", url.Values{})
	}
	list, _ := st.Jobs(t.Context(), 10)
	if len(list) != 1 || list[0].By != "ops" || list[0].Subject != "org.a.x/report/" || list[0].Args != `"<i>all"` {
		t.Errorf("jobs: %+v", list)
	}
	if p, _ := st.ProposalByID(t.Context(), "w"); p.State != store.ProposalDone {
		t.Errorf("approved: %s", p.State)
	}

	// The extension does not do this work any more, then it is off.
	for _, id := range []string{"gone", "off"} {
		if err := st.AddProposal(t.Context(), store.Proposal{ID: id, Extension: "org.a.x", Action: store.ProposeJob, Target: "nothing", Reason: "r",
			State: store.ProposalOpen, CreatedAt: s.Now(), ExpiresAt: s.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	ops.post(proposalsPath, proposalsPath+"/gone/approuver", url.Values{})
	if p, _ := st.ProposalByID(t.Context(), "gone"); p.State != store.ProposalFailed {
		t.Errorf("a work that is gone: %s", p.State)
	}
	e, _ = st.ExtensionByID(t.Context(), "org.a.x")
	e.Enabled = false
	if _, err := st.SaveExtension(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	ops.post(proposalsPath, proposalsPath+"/off/approuver", url.Values{})
	if p, _ := st.ProposalByID(t.Context(), "off"); p.State != store.ProposalOpen {
		t.Errorf("approved although the extension is off: %s", p.State)
	}
}

// A backup is approved from the list, or allowed in advance. The extension
// learns why one could not be made.
func TestProposedBackup(t *testing.T) {
	s, st, p, _, _, _ := moveServer(t)
	s.Running = &extension.Supervisor{Store: st, Now: s.Now, Logf: t.Logf}
	s.RegisterJobs()
	asking(t, s, st)
	h, err := s.Handler()
	if err != nil {
		t.Fatal(err)
	}
	compta, ops := &browser{t: t, h: h}, &browser{t: t, h: h}
	compta.login("compta", testPassword)
	ops.login("ops", testPassword)
	const server = "pterodactyl:eu:11"
	if err := st.AddProposal(t.Context(), store.Proposal{ID: "b1", Extension: "org.a.x", Action: store.ProposeBackup, Target: server, Title: "Veilleur", Reason: "r", State: store.ProposalOpen,
		CreatedAt: s.Now(), ExpiresAt: s.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if res, _ := compta.post(proposalsPath, proposalsPath+"/b1/approuver", url.Values{}); res.StatusCode != http.StatusNotFound || len(p.snaps) != 0 {
		t.Errorf("without the right: %d", res.StatusCode)
	}
	if _, body := ops.get(proposalsPath); !strings.Contains(body, "Sauvegarder le serveur") || !strings.Contains(body, "/b1/approuver") {
		t.Errorf("list: %s", body)
	}
	ops.post(proposalsPath, proposalsPath+"/b1/approuver", url.Values{})
	ops.post(proposalsPath, proposalsPath+"/b1/approuver", url.Values{}) // not twice
	var got store.Proposal
	for range 500 {
		if got, _ = st.ProposalByID(t.Context(), "b1"); got.State != store.ProposalOpen && got.State != store.ProposalRunning {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	p.mu.Lock()
	made := len(p.snaps)
	p.mu.Unlock()
	if got.State != store.ProposalDone || got.DecidedBy != "ops" || got.Backup == "" || made != 1 {
		t.Fatalf("approved: %+v, %d backups", got, made)
	}
	// The backup runs beside the approval: either may be noted last.
	if audit, _ := st.ListAudit(t.Context(), store.AuditFilter{Target: server}); !slices.ContainsFunc(audit, func(e store.AuditEvent) bool {
		return e.Actor == "ops" && e.Action == "backup.create" && e.Step == store.StepDone
	}) {
		t.Errorf("audit: %+v", audit)
	}

	try := func(target string) extension.Outcome {
		out, err := s.actFor(t.Context(), store.Proposal{Extension: "org.a.x", Action: store.ProposeBackup, Target: target, Auto: true})
		if (err == nil) != (out.State == store.ProposalDone) {
			t.Errorf("%s: %+v, %v", target, out, err)
		}
		return out
	}
	if out := try(server); out.Backup == "" || out.Problem != "" {
		t.Errorf("in advance: %+v", out)
	}
	p.full = true
	if out := try(server); out.Problem != protocol.ProblemFull {
		t.Errorf("full: %+v", out)
	}
	p.full, p.busy = false, true
	if out := try(server); out.Problem != protocol.ProblemBusy {
		t.Errorf("busy: %+v", out)
	}
	p.busy, p.often = false, true
	if out := try(server); out.Problem != protocol.ProblemBusy {
		t.Errorf("too often: %+v", out)
	}
	p.often = false
	release, err := s.Keys.Take(t.Context(), server)
	if err != nil {
		t.Fatal(err)
	}
	if out := try(server); out.Problem != protocol.ProblemBusy {
		t.Errorf("in use: %+v", out)
	}
	release()
	if len(p.snaps) != 2 {
		t.Errorf("%d backups, want 2", len(p.snaps))
	}

	// Rotation: b1 made one, the client another.
	p.snaps["client"] = map[string]string{}
	out, err := s.actFor(t.Context(), store.Proposal{Extension: "org.a.x", Action: store.ProposeBackup, Target: server, Auto: true, Keep: 1})
	_, old := p.snaps[got.Backup]
	_, client := p.snaps["client"]
	if err != nil || old || !client || len(p.snaps) != 3 || !strings.Contains(out.Note, "Anciennes supprimées : 1") {
		t.Errorf("rotation: %+v, %v, %v", out, err, p.snaps)
	}
	if _, err := s.actFor(t.Context(), store.Proposal{Extension: "org.b.x", Action: store.ProposeBackup, Target: server, Auto: true, Keep: 1}); err != nil || len(p.snaps) != 4 {
		t.Errorf("another extension deleted: %v, %v", err, p.snaps)
	}
}
