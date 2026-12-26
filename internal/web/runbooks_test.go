package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/automate"
	"github.com/kenyrb974/cairn/internal/store"
)

func TestRunbooks(t *testing.T) {
	_, st, _, h := liveServer(t)
	ops, reader := loginAs(t, st, h, "tech1", store.RoleTech), loginAs(t, st, h, "compta1", store.RoleBilling)
	form := url.Values{"title": {"Serveur <resté> allumé"}, "when": {"Après une résiliation"}, "code": {"D02", "D02", "nope"},
		"steps": {"Vérifie la facture /facturation/services\nCoupe-le\nPréviens le client"}}

	res, body := ops.post("/", "/procedures/nouvelle", url.Values{"title": {"x"}, "steps": {""}, "when": {"garde-moi"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "garde-moi") {
		t.Errorf("no step: %d", res.StatusCode)
	}
	if res, _ = reader.post("/", "/procedures/nouvelle", form); res.StatusCode != http.StatusForbidden {
		t.Errorf("a reader wrote one: %d", res.StatusCode)
	}
	res, _ = ops.post("/", "/procedures/nouvelle", form)
	page := res.Header.Get("Location")
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(page, "/procedures/") {
		t.Fatalf("%d %s", res.StatusCode, page)
	}
	list, _ := st.Runbooks(t.Context())
	if len(list) != 1 || len(list[0].Codes) != 1 || list[0].Steps[0].Link != "/facturation/services" || list[0].By != "tech1" {
		t.Fatalf("%+v", list)
	}
	if _, body = reader.get(page); !strings.Contains(body, "Serveur &lt;resté&gt; allumé") || strings.Contains(body, "/suivre") {
		t.Error("the reader must read it, without a button")
	}
	for _, p := range []string{"/anomalies", "/anomalies?code=D02", "/procedures"} {
		if _, body = ops.get(p); !strings.Contains(body, `href="`+page+`"`) {
			t.Errorf("%s does not lead to it", p)
		}
	}
	if _, body = ops.get("/anomalies?code=D03"); !strings.Contains(body, "/procedures/nouvelle?code=D03") {
		t.Error("no way to write one for a rule without any")
	}

	// Two people change it from the same page: the second loses nothing.
	form.Set("rev", "1")
	if res, _ = ops.post("/", page+"/modifier", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("change: %d", res.StatusCode)
	}
	form.Set("title", "Mon autre titre")
	if res, body = ops.post("/", page+"/modifier", form); res.StatusCode != http.StatusConflict || !strings.Contains(body, "Mon autre titre") {
		t.Errorf("an old page replaced a newer one: %d", res.StatusCode)
	}

	res, _ = ops.post("/", page+"/suivre", url.Values{"about": {"smp-42"}})
	use := res.Header.Get("Location")
	id := strings.TrimPrefix(use, "/suivis/")
	if res, _ = reader.post("/", use+"/etape", url.Values{"step": {"0"}, "state": {"done"}}); res.StatusCode != http.StatusForbidden {
		t.Errorf("a reader answered: %d", res.StatusCode)
	}
	answer := func(step, state, note string) int {
		res, _ := ops.post("/", use+"/etape", url.Values{"step": {step}, "state": {state}, "note": {note}})
		return res.StatusCode
	}
	answer("0", "done", "payée")
	answer("0", "skipped", "trop tard")
	answer("1", "skipped", "")
	answer("1", "", "")
	for _, bad := range [][2]string{{"9", "done"}, {"-1", "done"}, {"x", "done"}, {"1", "other"}} {
		if c := answer(bad[0], bad[1], ""); c != http.StatusNotFound {
			t.Errorf("%v: %d", bad, c)
		}
	}
	u, err := st.RunbookUse(t.Context(), id)
	if err != nil || u.About != "smp-42" || u.Steps[0].State != store.UseDone || u.Steps[0].Note != "payée" || u.Steps[0].By != "tech1" || u.Steps[1].State != "" || u.Left() != 2 {
		t.Fatalf("%v %+v", err, u)
	}

	// The runbook goes, what was done stays.
	ops.post("/", page+"/supprimer", url.Values{})
	if l, _ := st.Runbooks(t.Context()); len(l) != 1 {
		t.Error("deleted without the box")
	}
	ops.post("/", page+"/supprimer", url.Values{"sure": {"yes"}})
	if l, _ := st.Runbooks(t.Context()); len(l) != 0 {
		t.Error("not deleted")
	}
	ops.post("/", use+"/finir", url.Values{"solved": {"yes"}, "note": {"facture en double"}})
	ops.post("/", use+"/finir", url.Values{"solved": {"no"}})
	answer("1", "done", "")
	u, _ = st.RunbookUse(t.Context(), id)
	if u.EndedAt == nil || !u.Solved || u.Note != "facture en double" || u.Steps[1].State != "" {
		t.Errorf("after the end: %+v", u)
	}
	if res, body = reader.get(use); res.StatusCode != 200 || !strings.Contains(body, "facture en double") || strings.Contains(body, "<form class=\"form\" method=\"post\" action=\"/suivis") {
		t.Errorf("history: %d", res.StatusCode)
	}
}

func TestAutomationOpensARunbook(t *testing.T) {
	s, st, _, _ := liveServer(t)
	sent := withAutomations(t, s, st)
	s.Automations.Open = s.OpenRunbook
	h := handler(t, s)
	if err := st.SaveRunbook(t.Context(), store.Runbook{ID: "rb", Title: "Place à faire", Steps: []store.RunbookStep{{Text: "Regarder"}}}); err != nil {
		t.Fatal(err)
	}
	tech, bill := loginAs(t, st, h, "tech1", store.RoleTech), loginAs(t, st, h, "compta1", store.RoleBilling)
	edit := "/systeme/automatisations/regles/ram"
	in := automationInput(url.Values{"quand": {"machine_memory"}, "name": {"RAM"}, "threshold": {"90"}, "version": {"1"}, "runbook": {"nope"}})
	if res, _ := tech.post(edit, edit, in); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("a runbook that does not exist: %d", res.StatusCode)
	}
	in.Set("runbook", "rb")
	in.Set("try", "1")
	if _, body := tech.post(edit, edit, in); !strings.Contains(body, "Procédure à suivre dans Cairn : Place à faire") {
		t.Error("the preview does not name the runbook")
	}
	in.Del("try")
	if res, _ := tech.post(edit, edit, in); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d", res.StatusCode)
	}
	if _, body := tech.get("/systeme/automatisations"); !strings.Contains(body, "<strong>Place à faire</strong>") {
		t.Error("the list does not name the runbook")
	}

	s.Automations.Pass(t.Context())
	if len(*sent) != 1 || !strings.Contains((*sent)[0], "Procédure à suivre dans Cairn : Place à faire") {
		t.Fatalf("sent %q", *sent)
	}
	uses, _ := st.RunbookUses(t.Context(), 10)
	if len(uses) != 1 || uses[0].Rule != "ram" || !strings.HasPrefix(uses[0].About, "RAM : pve1") || uses[0].Left() != 1 {
		t.Fatalf("%+v", uses)
	}
	page := "/suivis/" + uses[0].ID
	for _, p := range []string{"/procedures", "/systeme/automatisations"} {
		if _, body := tech.get(p); !strings.Contains(body, page) {
			t.Errorf("%s does not lead to it", p)
		}
	}
	// Machines are not for this role: neither is what opened it.
	if res, _ := bill.get(page); res.StatusCode != http.StatusNotFound {
		t.Errorf("billing reads it: %d", res.StatusCode)
	}
	if _, body := bill.get("/procedures"); strings.Contains(body, page) || !strings.Contains(body, "Place à faire") {
		t.Error("billing must see the runbook, not this use")
	}

	// One at a time, until it ends.
	rule := automate.Rule{ID: "ram", Name: "RAM", Trigger: "machine_memory", Runbook: "rb"}
	if id, _, err := s.OpenRunbook(t.Context(), rule, nil); err != nil || id != uses[0].ID {
		t.Errorf("a second one: %s %v", id, err)
	}
	tech.post("/", page+"/finir", url.Values{"solved": {"yes"}})
	if id, _, err := s.OpenRunbook(t.Context(), rule, nil); err != nil || id == uses[0].ID {
		t.Errorf("after the end: %s %v", id, err)
	}
	if err := st.DeleteRunbook(t.Context(), "rb"); err != nil {
		t.Fatal(err)
	}
	if _, body := tech.get("/systeme/automatisations"); !strings.Contains(body, "La procédure choisie a été supprimée") {
		t.Error("nothing says the runbook is gone")
	}
}
