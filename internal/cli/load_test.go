package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/portal"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/mongostore"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/web"
)

// fakeHoster answers like ClientXCMS and Pterodactyl for an invented
// hoster of any size: one server per service, one customer for two, one
// node of five hundred ports for a hundred servers, months paid invoices
// per service.
type fakeHoster struct {
	services, months int
	delay            time.Duration // of each answer
	now              time.Time

	mu    sync.Mutex
	calls int
}

const loadPerPage = 100

func (f *fakeHoster) customers() int { return (f.services + 1) / 2 }
func (f *fakeHoster) nodes() int     { return (f.services + 99) / 100 }

func (f *fakeHoster) customer(id int) map[string]any {
	return map[string]any{"id": id, "email": fmt.Sprintf("client%d@example.net", id), "firstname": "Client", "lastname": strconv.Itoa(id)}
}

func (f *fakeHoster) service(id int) map[string]any {
	c := (id + 1) / 2
	return map[string]any{"id": id, "customer_id": c, "name": fmt.Sprintf("serveur-%d", id), "type": "pterodactyl", "product_id": id%12 + 1,
		"status": "active", "created_at": f.now.AddDate(0, 0, -id%700).Format(time.RFC3339), "expires_at": f.now.AddDate(0, 0, id%30+1).Format(time.RFC3339),
		"data": map[string]any{"server_id": id}, "customer": f.customer(c)}
}

func (f *fakeHoster) allocation(id int) map[string]any {
	return map[string]any{"id": id, "ip": fmt.Sprintf("10.%d.%d.1", id/100/250, id/100%250), "port": 25000 + id%100, "assigned": true}
}

func (f *fakeHoster) server(id int) map[string]any {
	return map[string]any{"id": id, "external_id": strconv.Itoa(id), "uuid": fmt.Sprintf("%08d-0000-4000-8000-000000000000", id), "name": fmt.Sprintf("serveur-%d", id),
		"suspended": id%50 == 0, // a gap to report for one service in fifty
		"user":      (id + 1) / 2, "node": (id-1)/100 + 1, "allocation": id, "limits": map[string]any{"memory": 4096, "disk": 10240, "cpu": 200},
		"relationships": map[string]any{"user": map[string]any{"attributes": f.customer((id + 1) / 2)},
			"allocations": map[string]any{"data": []any{map[string]any{"attributes": f.allocation(id)}}}}}
}

func (f *fakeHoster) invoice(id int) map[string]any {
	service := (id-1)%f.services + 1
	month := f.months - (id-1)/f.services
	return map[string]any{"id": id, "invoice_number": fmt.Sprintf("FAC-%07d", id), "status": "paid", "total": "9.90", "paymethod": "stripe",
		"paid_at": f.now.AddDate(0, 0, -30*month).Format(time.RFC3339), "customer_id": (service + 1) / 2, "customer": f.customer((service + 1) / 2),
		"items": []any{map[string]any{"type": "service", "related_id": service}}}
}

func (f *fakeHoster) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	time.Sleep(f.delay)
	page := max(1, atoi(r.URL.Query().Get("page")))
	billing := func(total int, one func(int) map[string]any) {
		data := []any{}
		for id := (page-1)*loadPerPage + 1; id <= min(total, page*loadPerPage); id++ {
			data = append(data, one(id))
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data, "meta": map[string]any{"current_page": page, "last_page": (total + loadPerPage - 1) / loadPerPage, "total": total}})
	}
	panel := func(total, first int, one func(int) map[string]any) {
		data := []any{}
		for id := (page-1)*loadPerPage + 1; id <= min(total, page*loadPerPage); id++ {
			data = append(data, map[string]any{"attributes": one(first + id)})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data, "meta": map[string]any{"pagination": map[string]any{"total": total, "current_page": page, "total_pages": (total + loadPerPage - 1) / loadPerPage}}})
	}
	switch p := r.URL.Path; {
	case p == "/api/application/customers":
		billing(f.customers(), f.customer)
	case p == "/api/application/services":
		billing(f.services, f.service)
	case p == "/api/application/invoices" && r.URL.Query().Get("filter[status]") == "paid":
		billing(f.services*f.months, f.invoice)
	case p == "/api/application/invoices":
		billing(0, nil)
	case p == "/api/application/servers":
		panel(f.services, 0, f.server)
	case p == "/api/application/nodes":
		panel(f.nodes(), 0, func(id int) map[string]any {
			return map[string]any{"id": id, "name": fmt.Sprintf("node%d", id), "fqdn": fmt.Sprintf("node%d.example.net", id), "scheme": "https", "daemon_listen": 8080,
				"memory": 512 << 10, "disk": 2 << 20, "allocated_resources": map[string]any{"memory": 400 << 10, "disk": 1 << 20}}
		})
	case strings.HasSuffix(p, "/allocations"):
		node := atoi(strings.Split(p, "/")[4])
		panel(500, 0, func(id int) map[string]any {
			a := f.allocation((node-1)*100 + id)
			if id > 100 {
				a = map[string]any{"id": 1_000_000 + node*1000 + id, "ip": "10.250.0.1", "port": 26000 + id, "assigned": false}
			}
			return a
		})
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeHoster) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

func envInt(name string, or int) int {
	if n := atoi(os.Getenv(name)); n > 0 {
		return n
	}
	return or
}

// TestLoad fills a throwaway database with an invented hoster read through
// the real adapters, then measures the console and the customer portal on it. It only runs when
// asked, because it takes minutes:
//
//	CAIRN_LOAD=5000 CAIRN_TEST_MONGO_URI=... go test ./internal/cli -run TestLoad -v -timeout 30m
//
// CAIRN_LOAD is the number of services, CAIRN_LOAD_MONTHS (12) the paid
// months of each, CAIRN_LOAD_USERS (10) how many people click at once,
// CAIRN_LOAD_DELAY (0) the milliseconds each source takes to answer.
func TestLoad(t *testing.T) {
	n := atoi(os.Getenv("CAIRN_LOAD"))
	if n == 0 {
		t.Skip("CAIRN_LOAD not set")
	}
	m := newMachine(t, "load")
	fake := &fakeHoster{services: n, months: envInt("CAIRN_LOAD_MONTHS", 12), delay: time.Duration(envInt("CAIRN_LOAD_DELAY", 0)) * time.Millisecond, now: time.Now()}
	src := httptest.NewServer(fake)
	defer src.Close()
	m.vars["A"], m.vars["B"] = "x", "y"
	m.write("cairn.json", fmt.Sprintf(`{"sources":[{"name":"main","type":"clientxcms","url":%q,"token_env":"A"},{"name":"eu","type":"pterodactyl","url":%q,"token_env":"B"}],
		"store":{"type":"mongo","uri_env":"CAIRN_MONGO_URI","database":%q}}`, src.URL, src.URL, m.db))
	m.addUser("keny")
	env := Env{In: strings.NewReader(""), Out: &m.out, Err: &m.err, Getenv: func(k string) string { return m.vars[k] }}
	ctx := t.Context()

	f := collectFlags{config: m.path("cairn.json"), timeout: 10 * time.Minute}
	sess, err := f.open(env)
	if err != nil {
		t.Fatal(err)
	}
	sess.logf = t.Logf
	st := m.open(false)
	defer st.Close(context.Background())
	if err := sess.attach(ctx, st, env, settingsFiles{finance: m.path("finance.json")}); err != nil {
		t.Fatal(err)
	}
	timed := func(what string, fn func() error) time.Duration {
		t.Helper()
		start := time.Now()
		if err := fn(); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		d := time.Since(start)
		t.Logf("%-34s %8s", what, d.Round(time.Millisecond))
		return d
	}
	op := liveOperator{sess}
	inv := op.Collect(ctx)
	for what, ctx := range map[string]context.Context{"read the sources": ctx, "read them again, routine": httpx.Routine(ctx)} {
		before := fake.count()
		timed(what, func() error { inv = op.Collect(ctx); return nil })
		t.Logf("%-34s %8d requests", what, fake.count()-before)
	}
	if len(inv.Errors) > 0 || len(inv.Services) != n || len(inv.Servers) != n || len(inv.Links) != n {
		t.Fatalf("read %d services, %d servers, %d links, errors %v", len(inv.Services), len(inv.Servers), len(inv.Links), inv.Errors)
	}
	raw, _ := json.Marshal(inv)
	t.Logf("%d services, inventory %.1f MB", n, float64(len(raw))/(1<<20))
	timed("save the inventory", func() error { return st.SaveInventory(ctx, inv) })
	timed("save it again", func() error { return st.SaveInventory(ctx, inv) })
	ledger := &finance.Ledger{Store: st, Now: time.Now, Actor: "test"}
	importAll := func() error {
		for _, r := range finance.Sync(ctx, ledger, op.PaymentSources(), inv, &finance.Settings{}, time.Time{}, time.UTC) {
			if r.Err != nil {
				return r.Err
			}
		}
		return nil
	}
	timed(fmt.Sprintf("import %d payments", n*fake.months), importAll)
	timed("import again, nothing new", importAll)

	srv := &web.Server{Store: st, Settings: sess.settings, Loc: time.UTC, Now: time.Now, AccountBox: m.box(), Logf: t.Logf, Operator: op, StaleAfter: 24 * time.Hour}
	h, err := srv.Handler()
	if err != nil {
		t.Fatal(err)
	}
	console := httptest.NewServer(h)
	defer console.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Transport: &http.Transport{MaxIdleConnsPerHost: 100}}
	login, _ := http.NewRequest(http.MethodPost, console.URL+"/connexion", strings.NewReader(url.Values{"name": {"keny"}, "password": {"a-long-enough-password"}}.Encode()))
	login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	login.Header.Set("Origin", console.URL)
	if res, err := client.Do(login); err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("sign-in: %v %v", res, err)
	}
	get := func(path string) (time.Duration, int, int) {
		start := time.Now()
		res, err := client.Get(console.URL + path)
		if err != nil {
			t.Error(err)
			return 0, 0, 0
		}
		size, _ := io.Copy(io.Discard, res.Body)
		res.Body.Close()
		return time.Since(start), res.StatusCode, int(size)
	}
	mid := strconv.Itoa(n / 2)
	paths := []string{"/", "/anomalies", "/changements", "/recherche?q=client" + mid, "/recherche/suggestions?q=serveur-" + mid,
		"/facturation/clients", "/facturation/clients/clientxcms:main:" + strconv.Itoa(n/4), "/facturation/services", "/facturation/services/clientxcms:main:" + mid,
		"/facturation/rentabilite", "/facturation/livre", "/facturation/croissance", "/facturation/reglements", "/facturation/factures",
		"/infra/serveurs", "/infra/serveurs/pterodactyl:eu:" + mid, "/infra/nodes", "/infra/capacite", "/infra/performances", "/reseau", "/reseau/adresses", "/infra/statut", "/systeme/journal"}
	for _, p := range paths {
		var ds []time.Duration
		var code, size int
		for range 3 {
			var d time.Duration
			d, code, size = get(p)
			ds = append(ds, d)
		}
		slices.Sort(ds)
		t.Logf("%-46s %d %8s %7d kB", p, code, ds[1].Round(time.Millisecond), size>>10)
		if code != http.StatusOK {
			t.Errorf("%s: %d", p, code)
		}
	}

	users := envInt("CAIRN_LOAD_USERS", 10)
	if f := os.Getenv("CAIRN_LOAD_PROFILE"); f != "" { // CPU of the slow page, for go tool pprof
		out, err := os.Create(f)
		if err != nil {
			t.Fatal(err)
		}
		pprof.StartCPUProfile(out)
		defer pprof.StopCPUProfile()
	}
	underLoad(t, users, paths, func(_ int, path string) (time.Duration, int) { d, code, _ := get(path); return d, code })
	loadPortal(t, m, st, users)
}

// underLoad has several people open pages at once.
func underLoad(t *testing.T, users int, paths []string, get func(user int, path string) (time.Duration, int)) {
	t.Helper()
	const each = 20
	var mu sync.Mutex
	var all []time.Duration
	var peak uint64
	var wg sync.WaitGroup
	start := time.Now()
	for u := range users {
		wg.Go(func() {
			for i := range each {
				d, code := get(u, paths[(u*7+i)%len(paths)])
				mu.Lock()
				all = append(all, d)
				var ms runtime.MemStats
				runtime.ReadMemStats(&ms)
				peak = max(peak, ms.HeapAlloc)
				mu.Unlock()
				if code != http.StatusOK {
					t.Errorf("under load: %d", code)
				}
			}
		})
	}
	wg.Wait()
	slices.Sort(all)
	t.Logf("%d people at once: %.1f pages/s, half under %s, 95%% under %s, memory %d MB", users, float64(len(all))/time.Since(start).Seconds(),
		all[len(all)/2].Round(time.Millisecond), all[len(all)*95/100].Round(time.Millisecond), peak>>20)
}

// loadPortal measures the customer portal on the same database: every
// customer has an account, and some of them click at once.
func loadPortal(t *testing.T, m *machine, st *mongostore.Store, users int) {
	ctx, now := t.Context(), time.Now()
	inv, err := st.LatestInventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SavePortalSettings(ctx, tenant.Settings{Open: true, Title: "Load", History: true, Security: true}); err != nil {
		t.Fatal(err)
	}
	const password = "a-long-enough-password"
	hash, err := store.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range inv.Customers {
		id := "c" + strconv.Itoa(i)
		if err := st.CreateClient(ctx, tenant.Account{ID: id, Email: id + "@example.net", Name: id, PasswordHash: hash, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := st.CreateClientAccess(ctx, tenant.Access{ID: "a" + id, Account: id, Customer: c.Ref.String(), Rights: tenant.OwnerRights(), CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	srv := &portal.Server{Store: st, Now: time.Now, Loc: time.UTC, Version: "load", Box: m.box(), BehindTLSProxy: true, Logf: t.Logf}
	h, err := srv.Handler()
	if err != nil {
		t.Fatal(err)
	}
	site := httptest.NewServer(h)
	defer site.Close()
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 100}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	cookies := make([]string, users)
	// Each person comes from an address of their own, or the limit per
	// address answers instead of the page.
	do := func(user int, method, path, body string) *http.Response {
		req, _ := http.NewRequest(method, site.URL+path, strings.NewReader(body))
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", user%250+1))
		req.Header.Set("Origin", strings.Replace(site.URL, "http:", "https:", 1))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Cookie", cookies[user])
		res, err := client.Do(req)
		if err != nil {
			t.Error(err)
			return &http.Response{Body: http.NoBody}
		}
		return res
	}
	step := max(1, len(inv.Customers)/users)
	for u := range users {
		res := do(u, http.MethodPost, "/connexion", url.Values{"email": {fmt.Sprintf("c%d@example.net", u*step%len(inv.Customers))}, "password": {password}}.Encode())
		res.Body.Close()
		for _, c := range res.Cookies() {
			cookies[u] = c.Name + "=" + c.Value
		}
		if res.StatusCode != http.StatusSeeOther {
			t.Fatalf("portal sign-in: %d", res.StatusCode)
		}
	}
	get := func(user int, path string) (time.Duration, int) {
		start := time.Now()
		res := do(user, http.MethodGet, path, "")
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		return time.Since(start), res.StatusCode
	}
	paths := []string{"/", "/services", "/statistiques", "/historique", "/sauvegardes", "/protections", "/notifications", "/collaborateurs", "/securite", "/compte"}
	for _, p := range paths {
		var ds []time.Duration
		var code int
		for range 3 {
			var d time.Duration
			d, code = get(0, p)
			ds = append(ds, d)
		}
		slices.Sort(ds)
		t.Logf("portal %-39s %d %8s", p, code, ds[1].Round(time.Millisecond))
		if code != http.StatusOK {
			t.Errorf("portal %s: %d", p, code)
		}
	}
	underLoad(t, users, paths, get)
	start := time.Now()
	if err := st.SaveInventory(ctx, inv); err != nil {
		t.Fatal(err)
	}
	t.Logf("%-34s %8s", "save with every customer signed up", time.Since(start).Round(time.Millisecond))
}
