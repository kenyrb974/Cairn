package web

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/store/memory"
)

func mountedGet(t *testing.T, h http.Handler, path, cookie string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://cairn.test"+path, nil)
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestConsoleUnderAdmin follows every link from page to page: none may
// leave /admin, where the customer portal answers.
func TestConsoleUnderAdmin(t *testing.T) {
	s, st, _, h := liveServer(t)
	withConsoleSettings(t, s, st)
	withAutomations(t, s, st)
	if rec := mountedGet(t, h, "/admin?x=1", ""); rec.Code != http.StatusPermanentRedirect || rec.Header().Get("Location") != "/admin/?x=1" {
		t.Errorf("/admin: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if rec := mountedGet(t, h, "/admin/infra/nodes", ""); rec.Header().Get("Location") != "/admin/connexion?next=%2Finfra%2Fnodes" {
		t.Errorf("to the login: %s", rec.Header().Get("Location"))
	}
	if rec := mountedGet(t, h, "/administration", ""); strings.HasPrefix(rec.Header().Get("Location"), "/admin/") {
		t.Error("/administration is taken for /admin")
	}

	form := url.Values{"name": {"keny"}, "password": {testPassword}, "next": {"/infra/nodes"}}
	req := httptest.NewRequest(http.MethodPost, "http://cairn.test/admin/connexion", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://cairn.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	cookies := rec.Result().Cookies()
	if rec.Header().Get("Location") != "/admin/infra/nodes" || len(cookies) != 1 || cookies[0].Path != "/admin/" || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("login: %d %s %+v", rec.Code, rec.Header().Get("Location"), cookies)
	}
	session := cookies[0].Value

	addr := regexp.MustCompile(`\s(href|src|action|formaction)="([^"]*)"`)
	seen, queue := map[string]bool{"/admin/": true}, []string{"/admin/"}
	for len(queue) > 0 && len(seen) < 400 {
		path := queue[0]
		queue = queue[1:]
		rec := mountedGet(t, h, path, session)
		if rec.Code == http.StatusNotFound || rec.Code >= 500 {
			t.Errorf("%s: %d", path, rec.Code)
		}
		if to := rec.Header().Get("Location"); to != "" && !strings.HasPrefix(to, "/admin/") {
			t.Errorf("%s redirects to %s", path, to)
		}
		if !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
			continue
		}
		for _, m := range addr.FindAllStringSubmatch(rec.Body.String(), -1) {
			to := strings.ReplaceAll(m[2], "&amp;", "&")
			if strings.HasPrefix(to, "/") && !strings.HasPrefix(to, "/admin/") {
				t.Errorf("%s leads to %s", path, to)
				continue
			}
			to, _, _ = strings.Cut(to, "#")
			page, query, _ := strings.Cut(to, "?")
			if (m[1] == "href" || m[1] == "src") && strings.HasPrefix(to, "/admin/") && !seen[page] && !strings.Contains(page, "/langue/") {
				seen[page] = true
				if query != "" {
					page += "?" + query
				}
				queue = append(queue, page)
			}
		}
	}
	if len(seen) < 50 {
		t.Errorf("only %d pages followed", len(seen))
	}
	if body := mountedGet(t, h, "/admin/recherche/suggestions?q=alice", session).Body.String(); !strings.Contains(body, `"url":"/admin/facturation/clients/`) {
		t.Errorf("suggestions: %s", body)
	}
	if body := mountedGet(t, h, "/infra/nodes", session).Body.String(); strings.Contains(body, `"/admin/`) {
		t.Error("the root address changed too")
	}
}

// What a customer or a source writes is not an address of the page.
func TestMountLeavesTextAlone(t *testing.T) {
	page := `<a href="/x">href=&#34;/y&#34; content</a><a href="//else.example">e</a><a href="https://e.example/">e</a><a href="/">home</a><input value="/compte">`
	h := mounted(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusTeapot)
		w.Write([]byte(page[:30]))
		w.Write([]byte(page[30:]))
	}))
	rec := mountedGet(t, h, "/admin/p", "")
	want := `<a href="/admin/x">href=&#34;/y&#34; content</a><a href="//else.example">e</a><a href="https://e.example/">e</a><a href="/admin/">home</a><input value="/compte">`
	if rec.Code != http.StatusTeapot || rec.Body.String() != want {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

func TestSignInAddressUnderAdmin(t *testing.T) {
	s, _, _, _ := liveServer(t)
	withConsoleSettings(t, s, s.Store.(*memory.Store))
	for in, want := range map[string]string{"https://example.com/admin/": "https://example.com/admin", "https://example.com": "https://example.com"} {
		if got, err := s.Settings.PrepareSignInURL(in); err != nil || got != want {
			t.Errorf("%s: %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{"https://example.com/other", "http://example.com/admin", "/admin"} {
		if got, err := s.Settings.PrepareSignInURL(bad); err == nil {
			t.Errorf("%s accepted: %q", bad, got)
		}
	}
}

// TestExternalSignInUnderAdmin links an account and signs in with it, the
// console being at /admin all along.
func TestExternalSignInUnderAdmin(t *testing.T) {
	x := newTeam(t)
	if err := x.s.Settings.SaveSignInURL(context.Background(), teamHome+"/admin", 2, "keny"); err != nil {
		t.Fatal(err)
	}
	x.idp.SignIn(ops)
	travel := func(to string) string {
		c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := c.Get(to)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		back := res.Header.Get("Location")
		if !strings.HasPrefix(back, teamHome+"/admin/connexion/externe/sso/retour?") {
			t.Fatalf("the provider sends back to %q", back)
		}
		return strings.TrimPrefix(back, teamHome)
	}

	member := &browser{t: t, h: x.h}
	member.login("ops", testPassword)
	res, body := member.post("/admin/compte", "/admin/compte/externe/lier", url.Values{"id": {"sso"}, "password": {testPassword}})
	m := onwardRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("link: %d", res.StatusCode)
	}
	x.come(&browser{t: t, h: x.h}, travel(html.UnescapeString(m[1])), stateCookie(res))

	b := &browser{t: t, h: x.h}
	if _, body := b.get("/admin/connexion"); !strings.Contains(body, teamHome+"/admin/connexion/externe/sso?next=") {
		t.Error("the button leaves /admin")
	}
	res, _ = b.get("/admin/connexion/externe/sso?next=/infra/nodes")
	for _, c := range res.Cookies() {
		if c.Path != "/admin/connexion/externe/" {
			t.Errorf("cookie %s on %s", c.Name, c.Path)
		}
	}
	res, body = x.come(b, travel(res.Header.Get("Location")), stateCookie(res))
	if res.StatusCode != http.StatusOK || b.cookie == "" || !strings.Contains(body, `content="0;url=/admin/infra/nodes"`) {
		t.Errorf("sign-in: %d", res.StatusCode)
	}
}
