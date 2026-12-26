package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/assistant"
	"github.com/kenyrb974/cairn/internal/store"
)

func setAIBudget(t testing.TB, s *Server, tokens int) {
	t.Helper()
	st := s.Settings.State()
	c := *st.Assistant
	c.Monthly = tokens
	if err := s.Settings.SaveAssistant(context.Background(), c, st.AssistantMeta.Version, "test"); err != nil {
		t.Fatal(err)
	}
}

func TestAssistantUsageLog(t *testing.T) {
	s, st, h, f := assistantServer(t)
	f.usage = map[string]int{"prompt_tokens": 1234, "completion_tokens": 567}
	keny, bob := loginAs(t, st, h, "keny"), loginAs(t, st, h, "bob", store.RoleStaff)
	send := func(b *browser, question string) string {
		page := b.mustAsk(map[string]string{"question": question})
		b.post(page, page+"/envoyer", url.Values{})
		s.Wait(context.Background())
		_, body := b.get(page)
		return body
	}
	if body := send(keny, "texte-prive"); !strings.Contains(body, "Jetons lus : <strong>1 234</strong> Jetons écrits : <strong>567</strong>") || strings.Contains(body, "estimation de Cairn") {
		t.Error("the answer does not show its tokens")
	}
	f.usage = nil
	if body := send(bob, "texte-prive"); !strings.Contains(body, "estimation de Cairn") {
		t.Error("a guess is shown as a real count")
	}
	f.status = 429 // turned down: nothing was read
	send(bob, "texte-prive")

	uses, _ := st.AIUses(context.Background(), 10)
	if len(uses) != 3 {
		t.Fatalf("%d lines", len(uses))
	}
	if u := uses[2]; u.Account != "keny" || u.In != 1234 || u.Out != 567 || u.Guessed || u.State != store.AIDone {
		t.Errorf("first: %+v", u)
	}
	if u := uses[1]; u.Account != "bob" || u.In == 0 || u.Out == 0 || !u.Guessed {
		t.Errorf("guessed: %+v", u)
	}
	if u := uses[0]; u.In+u.Out != 0 || u.Guessed || u.State != store.AIFailed {
		t.Errorf("turned down: %+v", u)
	}
	_, body := keny.get(assistantUsage)
	for _, want := range []string{"1 234", "567", "bob", "modele-simule", "estimé", "Sans limite", "Échec"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page does not show %q", want)
		}
	}
	if strings.Contains(body, "texte-prive") {
		t.Error("the page shows the text")
	}
	if res, _ := bob.get(assistantUsage); res.StatusCode != http.StatusForbidden {
		t.Errorf("bob reads the log of the team: %d", res.StatusCode)
	}
}

func TestAssistantBudget(t *testing.T) {
	s, st, h, f := assistantServer(t)
	now := time.Date(2026, 3, 31, 12, 0, 0, 0, s.Loc)
	s.Now = func() time.Time { return now }
	setAIBudget(t, s, 10_000)
	f.usage = map[string]int{"prompt_tokens": 8_000, "completion_tokens": 500}
	b := loginAs(t, st, h, "keny")
	send := func(log string) (string, int) {
		page := b.mustAsk(map[string]string{"question": "x", "log": log})
		b.post(page, page+"/envoyer", url.Values{})
		s.Wait(context.Background())
		_, body := b.get(page)
		return body, len(f.requests())
	}
	if body, n := send(""); n != 1 || !strings.Contains(body, "Causes possibles") {
		t.Fatal("refused under the budget")
	}
	if _, body := b.get(assistantPath); !strings.Contains(body, "bientôt atteint. <strong>85 %") {
		t.Error("no warning at 85 %")
	}
	if body, n := send(strings.Repeat("ligne de journal\n", 400)); n != 1 || !strings.Contains(body, "pas assez de jetons") {
		t.Errorf("a text longer than what is left was sent (%d requests)", n)
	}
	f.usage["prompt_tokens"] = 2_000 // a short one passes, and its answer goes over
	if _, n := send(""); n != 2 {
		t.Error("a short request was refused")
	}
	if _, n := send(""); n != 2 {
		t.Error("sent over the budget")
	}
	for _, p := range []string{assistantPath, assistantSettings, assistantUsage} {
		if _, body := b.get(p); !strings.Contains(body, "budget de jetons du mois est atteint") {
			t.Errorf("%s does not tell", p)
		}
	}
	now = time.Date(2026, 4, 1, 0, 0, 1, 0, s.Loc)
	b = loginAs(t, st, h, "keny")
	if _, n := send(""); n != 3 {
		t.Error("the budget did not start again the next month")
	}
	if _, body := b.get(assistantUsage); !strings.Contains(body, "mars 2026") {
		t.Error("the month before is missing")
	}
}

// A stop of Cairn leaves the guess made before sending: it still counts.
func TestAssistantUsageOfACutRequest(t *testing.T) {
	s, st, _, _ := assistantServer(t)
	cfg := assistant.Config{Provider: assistant.Mistral, Model: "m", Monthly: 1000}
	if _, err := s.startAIUse(context.Background(), cfg, assistant.Prompt{User: strings.Repeat("a", 3000)}, "keny", "", false); err != nil {
		t.Fatal(err)
	}
	if got, err := s.aiBudget(context.Background(), cfg); err != nil || got.Used != 1000 || !got.Over() {
		t.Errorf("%+v %v", got, err)
	}
	u, _ := st.AIUses(context.Background(), 1)
	if u[0].State != store.AIRunning || !u[0].Guessed {
		t.Errorf("%+v", u)
	}
}

func TestAssistantBudgetForm(t *testing.T) {
	s, _, b := settingsBrowser(t)
	f := newFakeAI(t, "ok")
	page := assistantSettings + "?fournisseur=compatible"
	form := func(budget, version string) url.Values {
		return url.Values{"fournisseur": {"compatible"}, "url": {f.URL + "/v1"}, "model": {"m"}, "key": {aiKey}, "max_chars": {"8000"}, "daily": {"20"}, "monthly": {budget}, "accept": {"1"}, "version": {version}}
	}
	for _, bad := range []string{"0", "-5", "12", "beaucoup", "1.5", "2000000000"} {
		if res, body := b.post(page, assistantSettings, form(bad, "0")); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Budget de jetons invalide") {
			t.Errorf("%q accepted: %d", bad, res.StatusCode)
		}
	}
	if res, _ := b.post(page, assistantSettings, form("500 000", "0")); res.StatusCode != http.StatusSeeOther || s.Settings.State().Assistant.Monthly != 500_000 {
		t.Fatal("not saved")
	}
	if _, body := b.get(page); !strings.Contains(body, `value="500 000"`) {
		t.Error("the form does not show the budget")
	}
	if _, body := b.get(assistantUsage); !strings.Contains(body, "Test du réglage") {
		t.Error("the test is not in the log")
	}
	if res, _ := b.post(page, assistantSettings, form("", "1")); res.StatusCode != http.StatusSeeOther || s.Settings.State().Assistant.Monthly != 0 {
		t.Error("the limit cannot be removed")
	}
}
