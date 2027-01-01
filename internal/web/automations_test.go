package web

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/automate"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// withAutomations gives the console an engine with two rules, measures of
// one machine, and channels that write down what they receive.
func withAutomations(t testing.TB, s *Server, st *memory.Store) *[]string {
	t.Helper()
	sent := &[]string{}
	s.Automations = &automate.Engine{Store: st, Inventory: st.LatestInventory, Loc: s.Loc, Now: s.Now, Issue: RuleText,
		Channels: func() []string { return []string{"discord-equipe", "mail"} },
		Metrics:  []string{"memory_percent", "cpu_percent", "disk_percent", "temperature_c", "disk_temperature_c"},
		Samples: func(context.Context) ([]automate.Sample, error) {
			return []automate.Sample{{Ref: "proxmox:pve:pve1", Name: "pve1", Metric: "memory_percent", Value: 93.2, At: s.Now()}}, nil
		},
		Send: func(_ context.Context, ch string, m automate.Message) error {
			*sent = append(*sent, ch+"|"+messageText(m))
			return nil
		}}
	for _, r := range []automate.Rule{
		{ID: "ram", Name: "RAM trop haute", Trigger: "machine_memory", Threshold: 90, Minutes: 10, Mode: automate.On, Channels: []string{"mail"}, UpdatedBy: "test"},
		{ID: "susp", Name: "Client suspendu", Trigger: protocol.EventServiceSuspended, Mode: automate.On, UpdatedBy: "test"},
	} {
		if err := r.Check(); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveAutomationRule(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
	return sent
}

func automationInput(more url.Values) url.Values {
	f := url.Values{"quand": {"sold_memory"}, "name": {"Bientôt plein"}, "threshold": {"90,5"}, "minutes": {"0"}, "mode": {"on"}, "where": {"some"}, "channel": {"mail"},
		"day": {"0", "1", "2", "3", "4", "5", "6"}, "repeat": {"24"}, "resolved": {"1"}, "note": {"Commander une machine"}}
	for k, v := range more {
		f[k] = v
	}
	return f
}

func TestAutomations(t *testing.T) {
	s, st, _, h := liveServer(t)
	sent := withAutomations(t, s, st)
	ctx := context.Background()
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	const form = automationsPath + "/nouvelle?quand=sold_memory"
	const post = automationsPath + "/nouvelle"

	_, body := b.get(automationsPath)
	for _, w := range []string{"RAM trop haute", "Depuis au moins 10 min", "La mémoire vendue approche de la limite"} {
		if !strings.Contains(body, w) {
			t.Errorf("list: no %q", w)
		}
	}
	// A trial sends, saves and records nothing.
	before, _ := st.ListAudit(ctx, store.AuditFilter{})
	res, body := b.post(form, post, automationInput(url.Values{"try": {"1"}, "threshold": {"90"}}))
	if res.StatusCode != 200 || !strings.Contains(body, "eu1 : mémoire vendue 90,6 % (seuil 90 %)") || !strings.Contains(body, "Commander une machine") || !strings.Contains(body, "Rien à signaler") {
		t.Errorf("trial: %d\n%s", res.StatusCode, body)
	}
	rules, _ := st.AutomationRules(ctx)
	after, _ := st.ListAudit(ctx, store.AuditFilter{})
	if len(rules) != 2 || len(*sent) != 0 || len(after) != len(before) {
		t.Errorf("the trial changed something: %d rules, %q", len(rules), *sent)
	}
	// Refusals keep what was typed.
	for field, v := range map[string]string{"threshold": "beaucoup", "name": "", "minutes": "-4", "mode": "suspendre", "channel": "inconnu", "day": ""} {
		in := automationInput(url.Values{field: {v}})
		if v == "" {
			delete(in, field)
		}
		if res, body := b.post(form, post, in); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Commander une machine") {
			t.Errorf("%s=%q: %d", field, v, res.StatusCode)
		}
	}
	if res, _ := b.post(form, post, automationInput(url.Values{"quand": {"reboot"}})); res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown trigger: %d", res.StatusCode)
	}

	if res, _ := b.post(form, post, automationInput(nil)); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d", res.StatusCode)
	}
	rules, _ = st.AutomationRules(ctx)
	if len(rules) != 3 {
		t.Fatalf("rules %+v", rules)
	}
	x := rules[2]
	if x.Threshold != 90.5 || x.Repeat != 24 || x.UpdatedBy != "keny" || x.Days != nil {
		t.Errorf("saved %+v", x)
	}
	s.Automations.Pass(ctx)
	if len(*sent) != 1 || !strings.HasPrefix((*sent)[0], "mail|Bientôt plein\n• eu1 : mémoire vendue 90,6 % (seuil 90,5 %)") {
		t.Errorf("sent %q", *sent)
	}
	if _, body := b.get(automationHistoryPath); !strings.Contains(body, "mémoire vendue 90,6 %") || !strings.Contains(body, "Reçu par mail") {
		t.Error("the message is not in the history")
	}

	one := automationsPath + "/regles/" + x.ID
	b.post(automationsPath, one+"/mode", url.Values{"version": {"1"}})
	if rules, _ = st.AutomationRules(ctx); rules[2].Mode != automate.Off {
		t.Error("not paused")
	}
	// A page opened before that change does not undo it.
	if res, body := b.post(one, one, automationInput(url.Values{"version": {"1"}})); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "changé entre-temps") {
		t.Errorf("old version: %d", res.StatusCode)
	}
	b.post(one, one+"/retirer", url.Values{})
	if rules, _ = st.AutomationRules(ctx); len(rules) != 2 {
		t.Error("not removed")
	}
	ev, _ := st.ListAudit(ctx, store.AuditFilter{Target: "automation:" + x.ID})
	got := map[string]bool{}
	for _, e := range ev {
		got[e.Action+" "+string(e.Step)] = true
	}
	for _, w := range []string{"automation.create done", "automation.pause done", "automation.change failed", "automation.remove done"} {
		if !got[w] {
			t.Errorf("audit: no %q in %v", w, got)
		}
	}
}

// Whoever cannot open an area learns nothing of it through the rules.
func TestAutomationsFollowRoles(t *testing.T) {
	s, st, _, h := liveServer(t)
	withAutomations(t, s, st)
	ctx := context.Background()
	st.SaveAutomationRun(ctx, automate.Run{ID: "1", Rule: "susp", RuleName: "Client suspendu", Trigger: protocol.EventServiceSuspended, At: demoNow, Lines: []string{"chloe-smp"}, Status: automate.Sent})
	addUser(t, st, "tech", store.RoleTech)
	b := &browser{t: t, h: h}
	b.login("tech", testPassword)
	for _, p := range []string{automationsPath, automationHistoryPath, automationHistoryPath + "?regle=susp"} {
		if _, body := b.get(p); strings.Contains(body, "Client suspendu") || strings.Contains(body, "chloe-smp") || strings.Contains(body, "Un service est suspendu") {
			t.Errorf("%s shows a rule about customers", p)
		}
	}
	for _, p := range []string{automationsPath + "/regles/susp", automationsPath + "/nouvelle?quand=" + protocol.EventServiceSuspended} {
		if res, _ := b.get(p); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d", p, res.StatusCode)
		}
	}
	b.post(automationsPath, automationsPath+"/regles/susp/retirer", url.Values{})
	b.post(automationsPath, automationsPath+"/regles/susp/mode", url.Values{"version": {"1"}})
	if rules, _ := st.AutomationRules(ctx); len(rules) != 2 || rules[1].Mode != automate.On {
		t.Errorf("rules changed: %+v", rules)
	}
}

// Without measures, the triggers that need them are not offered.
func TestAutomationsWithoutMeasures(t *testing.T) {
	s, st, _, h := liveServer(t)
	withAutomations(t, s, st)
	s.Automations.Samples = nil
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	if _, body := b.get(automationsPath); strings.Contains(body, "quand=machine_memory") || !strings.Contains(body, "quand=node_down") {
		t.Error("triggers offered")
	}
	if res, _ := b.get(automationsPath + "/nouvelle?quand=machine_memory"); res.StatusCode != http.StatusNotFound {
		t.Errorf("form: %d", res.StatusCode)
	}
}

func TestAutomationsInEnglish(t *testing.T) {
	s, st, _, h := liveServer(t)
	withAutomations(t, s, st)
	s.Lang = "en"
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	check := func(path, body string) {
		t.Helper()
		for _, line := range strings.Split(tagRe.ReplaceAllString(body, "\n"), "\n") {
			line = strings.TrimSpace(line)
			if line != "" && isFrench(line) && !strings.Contains(line, "Client suspendu") && !strings.HasPrefix(line, "• ") {
				t.Errorf("%s: French left: %q", path, line)
			}
		}
	}
	for _, tr := range automate.Triggers {
		p := automationsPath + "/nouvelle?quand=" + tr.ID
		_, body := b.get(p)
		check(p, body)
		_, body = b.post(p, automationsPath+"/nouvelle", url.Values{"quand": {tr.ID}, "name": {"x"}, "threshold": {"90"}, "mode": {"on"}, "where": {"all"}, "day": {"1"}, "try": {"1"}})
		check(p+" (trial)", body)
	}
	for _, p := range []string{automationsPath, automationHistoryPath, automationsPath + "/regles/ram", automationsPath + "/nouvelle?modele=surcharge"} {
		_, body := b.get(p)
		check(p, body)
	}
	for _, e := range []error{automate.ErrName, automate.ErrTrigger, automate.ErrMode, automate.ErrThreshold, automate.ErrMinutes, automate.ErrRepeat, automate.ErrHours, automate.ErrDays, automate.ErrSeverity, automate.ErrText, automate.ErrTooMany, automate.ErrCond, automate.ErrCondText, automate.ErrCondNum, automate.ErrConds} {
		if isFrench(catalogs["en"].text(e.Error())) {
			t.Errorf("no English for %q", e)
		}
	}
}

// demoAutomations fills the demo console: invented measures, and channels
// that go nowhere.
func demoAutomations(t testing.TB, s *Server, st *memory.Store) {
	ctx := context.Background()
	s.Automations = &automate.Engine{Store: st, Inventory: st.LatestInventory, Loc: s.Loc, Logf: s.Logf, Issue: RuleText,
		Channels: func() []string { return []string{"discord-equipe", "telegram-astreinte"} },
		Metrics:  automate.UsageMetrics,
		Samples: func(ctx context.Context) ([]automate.Sample, error) { // those of demoUsage, as if just read
			list, err := automate.FromUsage(st, time.Now)(ctx)
			for i := range list {
				list[i].At = time.Now()
			}
			return list, err
		},
		Send: func(context.Context, string, automate.Message) error { return nil }}
	now := time.Now().UTC()
	for _, r := range []automate.Rule{
		{ID: "ram", Name: "RAM trop haute", Trigger: "machine_memory", Threshold: 90, Minutes: 10, Mode: automate.On, Resolved: true, Repeat: 6, Note: "Regarder quel serveur a grossi, puis en déplacer un."},
		{ID: "copie", Name: "Sauvegarde ratée", Trigger: protocol.EventBackupFailed, Mode: automate.On},
		{ID: "place", Name: "Bientôt plus de place à vendre", Trigger: "sold_memory", Threshold: 85, Mode: automate.Observe, From: "09:00", To: "19:00", Days: []int{1, 2, 3, 4, 5}},
		{ID: "gel", Name: "Serveur bloqué", Trigger: "server_cpu", Threshold: 95, Minutes: 15, Mode: automate.Observe, Conds: []automate.Cond{{Kind: "hours", Value: "22:00-07:00"}},
			Then: []automate.Step{{Do: automate.DoRestart}, {Do: automate.DoWait, Minutes: 10}, {Do: automate.DoCheck}, {Do: automate.DoMessage, Text: "Le redémarrage n'a pas suffi : regarde les logs."}},
			Else: []automate.Step{{Do: automate.DoMessage, Text: "En journée, l'équipe s'en occupe."}}},
	} {
		r.UpdatedAt, r.UpdatedBy = now, "demo"
		if err := r.Check(); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveAutomationRule(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	for i, r := range []automate.Run{
		{Rule: "copie", RuleName: "Sauvegarde ratée", Trigger: protocol.EventBackupFailed, Lines: []string{"chloe-smp : Sauvegarde automatique"}, Status: automate.Partial, SentTo: []string{"discord-equipe"}, Left: []string{"telegram-astreinte"}},
		{Rule: "ram", RuleName: "RAM trop haute", Trigger: "machine_memory", Lines: []string{"eu1 : mémoire 92,4 % (seuil 90 %), depuis 10 min"}, Status: automate.Sent, SentTo: []string{"discord-equipe", "telegram-astreinte"}},
		{Rule: "ram", RuleName: "RAM trop haute", Trigger: "machine_memory", Lines: []string{"eu1 : mémoire 81 % (seuil 90 %)"}, Over: true, Status: automate.Sent, SentTo: []string{"discord-equipe", "telegram-astreinte"}},
	} {
		r.ID, r.At = "demo"+strconv.Itoa(i), now.Add(time.Duration(i-12)*time.Hour)
		if err := st.SaveAutomationRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	at, end := now.Add(-3*time.Hour), now.Add(-3*time.Hour+4*time.Minute)
	if err := st.SaveAutomationFlow(ctx, automate.Flow{ID: "demo-suite", Rule: "gel", RuleName: "Serveur bloqué", Trigger: "server_cpu", At: at, Line: "alice-smp : processeur 99 % (seuil 95 %)", State: automate.FlowDone, Note: "le problème n'est plus là", EndedAt: &end,
		Steps: []automate.FlowStep{{Step: automate.Step{Do: automate.DoRestart}, State: automate.StepDone, Name: "alice-smp", Asked: true, At: &at, End: &end}, {Step: automate.Step{Do: automate.DoWait, Minutes: 10}, State: automate.StepDone, At: &at, End: &end}, {Step: automate.Step{Do: automate.DoCheck}}}}); err != nil {
		t.Fatal(err)
	}
	go s.Automations.Run(ctx)
}

// demoAsked is a restart that an automation asks for and that a person has
// to accept or refuse.
func demoAsked(t testing.TB, s *Server, st *memory.Store) {
	ctx, at, target := context.Background(), time.Now().UTC().Add(-4*time.Minute), ref("pterodactyl", "eu", "15")
	line := "bob-creative : processeur 98 % (seuil 95 %), depuis 15 min"
	if err := st.SaveAutomationFlow(ctx, automate.Flow{ID: "demo-demande", Rule: "gel", RuleName: "Serveur bloqué", Trigger: "server_cpu", At: at, Ref: target.String(), Line: line, State: automate.FlowRunning,
		Steps: []automate.FlowStep{{Step: automate.Step{Do: automate.DoRestart}, State: automate.StepAsked, Order: "demo-ordre", Name: "bob-creative", Asked: true, At: &at}, {Step: automate.Step{Do: automate.DoWait, Minutes: 10}}, {Step: automate.Step{Do: automate.DoCheck}}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.RuleActions().Do(ctx, automate.Order{ID: "demo-ordre", Rule: "gel", RuleName: "Serveur bloqué", Do: store.ProposeRestart, Target: target.String(), Name: "bob-creative", Reason: line}); err != nil {
		t.Fatal(err)
	}
}

// With the measures that Cairn keeps, a rule on the memory of a machine can
// be made.
func TestAutomationsOnUsage(t *testing.T) {
	s, st, _, h := liveServer(t)
	withAutomations(t, s, st)
	demoUsage(t, st, s.Now())
	s.Automations.Samples, s.Automations.Metrics = automate.FromUsage(st, s.Now), automate.UsageMetrics
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	_, body := b.get(automationsPath)
	if !strings.Contains(body, "quand=machine_memory") || !strings.Contains(body, "quand=machine_silent") || !strings.Contains(body, "quand=machine_disk_temperature") {
		t.Error("triggers offered")
	}
	p := automationsPath + "/nouvelle?quand=machine_memory"
	_, body = b.post(p, automationsPath+"/nouvelle", url.Values{"quand": {"machine_memory"}, "name": {"RAM"}, "threshold": {"1"}, "mode": {"on"}, "where": {"all"}, "day": {"1"}, "try": {"1"}})
	if !strings.Contains(body, "pve1 : mémoire") || !strings.Contains(body, "toutes les 5 minutes") || !strings.Contains(body, "machines saturées") {
		t.Error("trial")
	}
}

// Conditions are added line by line without a script, tried, kept and shown.
func TestAutomationConditions(t *testing.T) {
	s, st, _, h := liveServer(t)
	withAutomations(t, s, st)
	ctx := context.Background()
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	const post = automationsPath + "/nouvelle"
	if _, body := b.get(post + "?modele=surcharge"); !strings.Contains(body, `value="ge:cpu_percent" selected`) || !strings.Contains(body, "Machine à bout de souffle") {
		t.Error("the model does not fill the form")
	}
	in := automationInput(url.Values{"threshold": {"90"}, "cond": {"name_has", ""}, "cond_value": {"eu", ""}})
	in.Set("more", "1")
	res, body := b.post(post+"?quand=sold_memory", post, in)
	if res.StatusCode != 200 || strings.Count(body, `name="cond"`) != 3 || !strings.Contains(body, `value="eu"`) || !strings.Contains(body, "Commander une machine") {
		t.Errorf("one more line: %d", res.StatusCode)
	}
	in.Del("more")
	in.Set("try", "1")
	in["cond_value"] = []string{"us", ""}
	if _, body = b.post(post+"?quand=sold_memory", post, in); !strings.Contains(body, "Conditions non remplies") || strings.Contains(body, "Exemple de message") {
		t.Error("the trial ignores the conditions")
	}
	in.Del("try")
	for _, bad := range [][2]string{{"ge:cpu_percent", "80"}, {"name_has", ""}, {"count_ge", "zut"}, {"", "seul"}, {"rm", "1"}} {
		in["cond"], in["cond_value"] = []string{bad[0]}, []string{bad[1]}
		if res, _ := b.post(post+"?quand=sold_memory", post, in); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%v: %d", bad, res.StatusCode)
		}
	}
	in["cond"], in["cond_value"], in["cond_any"] = []string{"name_has", "unless:tunnel_down"}, []string{"eu", ""}, []string{"1"}
	if res, _ := b.post(post+"?quand=sold_memory", post, in); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d", res.StatusCode)
	}
	rules, _ := st.AutomationRules(ctx)
	x := rules[len(rules)-1]
	if len(x.Conds) != 2 || !x.Any {
		t.Fatalf("saved %+v", x)
	}
	if _, body = b.get(automationsPath); !strings.Contains(body, "« eu »") || !strings.Contains(body, "Aucun tunnel n&#39;est coupé") {
		t.Error("the list does not show them")
	}
	if _, body = b.get(post + "?copie=" + x.ID); !strings.Contains(body, "Copie de Bientôt plein") || !strings.Contains(body, `value="unless:tunnel_down" selected`) || strings.Contains(body, "/retirer") {
		t.Error("the copy is not a new rule with the same settings")
	}
}

// A rule also belongs to the areas its conditions talk about.
func TestAutomationConditionsFollowRoles(t *testing.T) {
	s, st, _, h := liveServer(t)
	withAutomations(t, s, st)
	r := automate.Rule{ID: "tun", Name: "Copie sans tunnel", Trigger: protocol.EventBackupFailed, Mode: automate.On, Conds: []automate.Cond{{Kind: "unless:tunnel_down"}}}
	if err := r.Check(); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveAutomationRule(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	addUser(t, st, "hyper", store.RoleInfra) // no right on the network
	b := &browser{t: t, h: h}
	b.login("hyper", testPassword)
	if _, body := b.get(automationsPath); strings.Contains(body, "Copie sans tunnel") || !strings.Contains(body, "RAM trop haute") {
		t.Error("the list ignores the area of the condition")
	}
	for _, p := range []string{"/regles/tun", "/nouvelle?copie=tun"} {
		if res, _ := b.get(automationsPath + p); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d", p, res.StatusCode)
		}
	}
	form := automationsPath + "/nouvelle?quand=" + protocol.EventBackupFailed
	if _, body := b.get(form); strings.Contains(body, "tunnel_down") {
		t.Error("condition offered")
	}
	if res, _ := b.post(form, automationsPath+"/nouvelle", automationInput(url.Values{"quand": {protocol.EventBackupFailed}, "cond": {"unless:tunnel_down"}, "cond_value": {""}})); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("condition accepted: %d", res.StatusCode)
	}
}
