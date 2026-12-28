package web

import (
	"html"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/store"
)

var pageLink = regexp.MustCompile(`href="(/[^"#]*)`)

// Following the links of the pages must never lead a role to a refusal.
func TestLinksFollowRoles(t *testing.T) {
	s, st, _, h := liveServer(t)
	withConsoleSettings(t, s, st)
	withAutomations(t, s, st)
	turnOnAssistant(t, s, "http://localhost:1", 50) // its links show
	demoStatus(t, st, demoNow, false)
	demoSLA(t, st, demoNow)
	demoUsage(t, st, demoNow)
	demoChecks(t, s)
	s.loginLimiter = newLimiter(1000, 1000)
	for _, role := range []string{store.RoleCEO, store.RoleAccountant, store.RoleStaff, store.RoleTech, store.RoleBilling, store.RoleInfra, store.RoleNetwork} {
		t.Run(role, func(t *testing.T) {
			addUser(t, st, "x-"+role, role)
			b := &browser{t: t, h: h}
			b.login("x-"+role, testPassword)
			from := map[string]string{"/": ""}
			for queue := []string{"/"}; len(queue) > 0; queue = queue[1:] {
				p := queue[0]
				res, body := b.get(p)
				if res.StatusCode == http.StatusForbidden {
					t.Errorf("%s links to %s, which is refused", from[p], p)
				}
				if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
					continue
				}
				for _, m := range pageLink.FindAllStringSubmatch(body, -1) {
					next, _, _ := strings.Cut(html.UnescapeString(m[1]), "?")
					if _, seen := from[next]; seen || strings.HasPrefix(next, "/static/") || strings.HasPrefix(next, "/langue/") || len(from) > 400 {
						continue
					}
					from[next] = p
					queue = append(queue, next)
				}
			}
			t.Logf("%d pages", len(from))
		})
	}
}
