package web

import (
	"context"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/automate"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// A long history is read to its first line, page after page.
func TestAuditIsReadToTheEnd(t *testing.T) {
	_, st, _, h := liveServer(t)
	ceo := loginAs(t, st, h, "boss", store.RoleCEO)
	first := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	const n = 2300
	for i := range n {
		step := store.StepDone
		if i == 7 {
			step = store.StepFailed
		}
		// Several events share an instant.
		if err := st.AppendAudit(context.Background(), store.AuditEvent{Time: first.Add(time.Duration(i/3) * time.Minute), Actor: "a", Action: "test", Target: fmt.Sprintf("t:%d:", i), Step: step}); err != nil {
			t.Fatal(err)
		}
	}
	target := regexp.MustCompile(`t:\d+:`)
	next := regexp.MustCompile(`href="([^"]*page=\d+[^"]*)"[^>]*rel="next"|rel="next"[^>]*href="([^"]*)"`)
	older := regexp.MustCompile(`href="([^"]+)">Voir les actions plus anciennes`)
	seen := map[string]bool{}
	path, steps := "/systeme/journal", 0
	for path != "" {
		if steps++; steps > 40 {
			t.Fatal("the pages never end")
		}
		_, body := ceo.get(path)
		for _, x := range target.FindAllString(body, -1) {
			seen[x] = true
		}
		here := path
		path = ""
		if m := next.FindStringSubmatch(body); m != nil {
			path = html.UnescapeString(m[1] + m[2])
		} else if m := older.FindStringSubmatch(body); m != nil {
			path = html.UnescapeString(m[1])
		}
		if path == here {
			t.Fatal("the page leads to itself:", path)
		}
	}
	if len(seen) != n {
		t.Errorf("%d events seen of %d, in %d pages", len(seen), n, steps)
	}

	// The step is looked for in the whole history, not in its last lines.
	if _, body := ceo.get("/systeme/journal?step=failed"); !strings.Contains(body, "t:7:") {
		t.Error("an old failure is not found")
	}
	// A day is read to its end, in the time zone of the console.
	if _, body := ceo.get("/systeme/journal?until=2026-03-01"); !strings.Contains(body, `value="2026-03-01"`) || !strings.Contains(body, "t:1979:") || strings.Contains(body, "t:1980:") {
		t.Error("wrong end of day")
	}
	if res, _ := ceo.get("/systeme/journal?until=demain"); res.StatusCode != 200 {
		t.Error("a wrong date breaks the page")
	}
}

// Every action written in the audit log has a name, in both languages.
func TestAuditActionsHaveNames(t *testing.T) {
	// Same form, never written in the audit log: kinds of jobs, requests of
	// an extension, events.
	other := strings.Fields(`automation.action automation.backup client.action extension.action extension.backup extension.resume
		finance.import server.backup server.export server.export.expire server.restart ticket.answered transfer.copy
		backup.failed backup.late finance.json portal.key status.html server.properties`)
	prefixes, missing := map[string]bool{}, map[string]bool{}
	for code, label := range auditLabels {
		prefix, _, _ := strings.Cut(code, ".")
		prefixes[prefix] = true
		if en := catalogs["en"].text(label); en == label && label != "Invitation" {
			t.Errorf("no English for %q (%s)", label, code)
		}
	}
	code := regexp.MustCompile(`"([a-z]+(?:\.[a-z0-9_]+)+)"`)
	inExtension := regexp.MustCompile(`a\.audited\(ctx, actor, "([a-z.]+)"`)
	for _, dir := range []string{".", "../action", "../cli", "../extension", "../overdue", "../portal", "../tasks"} {
		files, err := filepath.Glob(dir + "/*.go")
		if err != nil || len(files) == 0 {
			t.Fatal(dir, err)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") || f == "auditlabels.go" {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range code.FindAllStringSubmatch(string(b), -1) {
				if prefix, _, _ := strings.Cut(m[1], "."); prefixes[prefix] && !slices.Contains(other, m[1]) {
					missing[m[1]] = true
				}
			}
			if dir == "../extension" {
				for _, m := range inExtension.FindAllStringSubmatch(string(b), -1) {
					missing["extension."+m[1]] = true
				}
			}
		}
	}
	if len(missing) < 100 {
		t.Fatalf("only %d actions found in the code", len(missing))
	}
	for c := range missing {
		if auditLabel(c) == c {
			t.Errorf("no name for %q in auditLabels", c)
		}
	}
}

// The history says who and what in words, and only what the account may read.
func TestAuditSaysNames(t *testing.T) {
	s, st, _, h := liveServer(t)
	withAutomations(t, s, st)
	ctx := context.Background()
	if err := st.SaveAutomationRule(ctx, automate.Rule{ID: "gel", Name: "Serveur bloqué", Trigger: "server_cpu", Threshold: 95, Minutes: 15, Mode: automate.On}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateClient(ctx, tenant.Account{ID: "abcd", Email: "alice@example.net", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for _, e := range []store.AuditEvent{
		{Actor: "automation:gel", Action: "restart", Target: "pterodactyl:eu:11"},
		{Actor: "client:abcd", Action: "client.backup", Target: "clientxcms:main:1"},
		{Actor: "cairn:tasks", Action: "task.inventory", Target: "tasks"},
		{Actor: "api:nuit/ab12", Action: "suspend", Target: "clientxcms:main:101"},
		{Actor: "boss", Action: "something.new", Target: "x"},
	} {
		e.Time, e.Step = s.Now(), store.StepDone
		if err := st.AppendAudit(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	_, body := loginAs(t, st, h, "boss2", store.RoleCEO).get("/systeme/journal")
	for _, want := range []string{"« Serveur bloqué »", "Redémarrer un serveur", ">survie-alice</a>", "« alice@example.net »", "Demander une sauvegarde", ">Alice Martin</a>", "Relire les systèmes", "something.new", "« nuit »", "<span>Automatisation</span>", "<span>Compte</span> « boss2 »", "actor=automation%3Agel"} {
		if !strings.Contains(body, want) {
			t.Errorf("history without %q", want)
		}
	}
	_, body = loginAs(t, st, h, "boss3", store.RoleCEO).get("/systeme/journal?actor=automation:gel")
	if !strings.Contains(body, "Redémarrer un serveur") || strings.Contains(body, "something.new") {
		t.Error("filter by author")
	}

	e := []store.AuditEvent{{Actor: "client:abcd", Action: "restart", Target: "pterodactyl:eu:11"}, {Actor: "automation:gel", Action: "suspend", Target: "clientxcms:main:101"}}
	ix, err := s.latestIndex(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ix.who = &viewer{User: store.User{Name: "x", Roles: []string{store.RoleNetwork}}}
	for _, row := range s.auditRows(ctx, ix.who, ix, e) {
		if row.TargetName != "" || row.ByName == "alice@example.net" || row.ByName == "Serveur bloqué" {
			t.Errorf("shown without the right to read it: %+v", row)
		}
	}
}
