package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/store"
)

func TestRestartFromConsole(t *testing.T) {
	s, st, f, h := liveServer(t)
	s.RestartWatch, s.RestartSettle = 50*time.Millisecond, time.Millisecond
	page := "/infra/serveurs/" + url.PathEscape("pterodactyl:eu:11")
	b := &browser{t: t, h: h}
	b.login("ops", testPassword)
	audit := func() []store.AuditEvent {
		ev, _ := st.ListAudit(context.Background(), store.AuditFilter{Target: "pterodactyl:eu:11"})
		return ev
	}
	send := func(confirm string) string {
		t.Helper()
		if res, _ := b.post(page+"/redemarrer", page+"/redemarrer", url.Values{"confirm": {confirm}}); res.StatusCode != http.StatusSeeOther {
			t.Fatalf("restart: %d", res.StatusCode)
		}
		_, body := b.get(page)
		return body
	}
	if _, body := b.get(page); !strings.Contains(body, page+"/redemarrer") {
		t.Error("no restart button on the server page")
	}
	n0 := len(audit())

	// Reading the plan or a wrong confirmation does nothing.
	if send("12"); len(f.calls) != 0 || len(audit()) != n0 {
		t.Fatalf("wrong confirmation: calls %v, audit %+v", f.calls, audit())
	}
	if body := send("11"); !strings.Contains(body, "Redémarrage vérifié") {
		t.Error("success not shown")
	}
	if ev := audit(); len(f.calls) != 1 || len(ev) != n0+2 || ev[0].Step != store.StepDone || ev[0].Actor != "ops" || ev[0].Action != "restart" {
		t.Fatalf("calls %v, audit %+v", f.calls, ev)
	}

	// Accepted by the panel but never seen: not a success.
	f.stuck, f.started = true, map[string]time.Time{}
	if body := send("11"); !strings.Contains(body, "pas encore visible") || audit()[0].Step != store.StepUnknown {
		t.Errorf("a restart that was not seen: %+v", audit()[0])
	}
	f.powerErr = &httpx.StatusError{Code: 409, URL: "POST", Body: "installing"}
	if body := send("11"); !strings.Contains(body, "Le panel refuse pour l") || audit()[0].Step != store.StepFailed {
		t.Errorf("refused restart: %+v", audit()[0])
	}
}

func TestRestartRefusals(t *testing.T) {
	s, st, f, h := liveServer(t)
	withConsoleSettings(t, s, st)
	b := &browser{t: t, h: h}
	b.login("ops", testPassword)
	// Server 12 is suspended: no button, and the address refuses.
	page := "/infra/serveurs/" + url.PathEscape("pterodactyl:eu:12")
	if _, body := b.get(page); strings.Contains(body, "/redemarrer") {
		t.Error("restart offered on a suspended server")
	}
	if res, body := b.get(page + "/redemarrer"); res.StatusCode != http.StatusConflict || !strings.Contains(body, "est suspendu") {
		t.Errorf("suspended: %d", res.StatusCode)
	}
	f.noPower = true
	if res, body := b.get("/infra/serveurs/" + url.PathEscape("pterodactyl:eu:11") + "/redemarrer"); res.StatusCode != http.StatusConflict || !strings.Contains(body, "Un administrateur de Cairn") || strings.Contains(body, "Ajouter la clé") {
		t.Errorf("no client key: %d", res.StatusCode)
	}
	admin := &browser{t: t, h: h}
	admin.login("keny", testPassword)
	if _, body := admin.get("/infra/serveurs/" + url.PathEscape("pterodactyl:eu:11") + "/redemarrer"); !strings.Contains(body, `href="/systeme/reglages/systemes/eu"`) {
		t.Error("an administrator gets no link to add the key")
	}
	if res, body := admin.get("/systeme/reglages/systemes/eu"); res.StatusCode != http.StatusOK || !strings.Contains(body, `name="client_token"`) {
		t.Errorf("the link does not lead to the field: %d", res.StatusCode)
	}
	if res, _ := b.get("/infra/serveurs/" + url.PathEscape("pterodactyl:eu:999") + "/redemarrer"); res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown server: %d", res.StatusCode)
	}
	if len(f.calls) != 0 {
		t.Errorf("calls: %v", f.calls)
	}
}
