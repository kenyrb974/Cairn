package web

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/drift"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
)

// The API is JSON under /api/v1. Every route except the OpenAPI document
// needs a bearer token (cairn token create, or Réglages › Jetons d'API) with the
// route's scope; writes need the ":write" scope of their space. Routes, parameters and the OpenAPI document come from
// one table (apiRoutes), so the documentation cannot drift from the code.

const (
	apiDefaultPerPage = 100
	apiMaxPerPage     = 500
)

type apiError struct {
	Error apiErrorBody `json:"error"`
}

type apiErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type listMeta struct {
	Total   int `json:"total"`
	Page    int `json:"page"`
	PerPage int `json:"per_page"`
	Pages   int `json:"pages"`
}

type listResponse struct {
	Data any      `json:"data"`
	Meta listMeta `json:"meta"`
}

func writeAPI(w http.ResponseWriter, r *http.Request, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	enc := json.NewEncoder(w)
	enc.Encode(v)
}

func apiFail(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	writeAPI(w, r, status, apiError{Error: apiErrorBody{Code: code, Message: msg}})
}

// apiPage reads page and per_page.
func apiPage(q url.Values, n int) (listMeta, int, int, error) {
	m := listMeta{Total: n, Page: 1, PerPage: apiDefaultPerPage}
	if v := q.Get("page"); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1 {
			return m, 0, 0, errors.New("page doit être un entier positif")
		}
		m.Page = p
	}
	if v := q.Get("per_page"); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1 || p > apiMaxPerPage {
			return m, 0, 0, errors.New("per_page doit être compris entre 1 et 500")
		}
		m.PerPage = p
	}
	m.Pages = max(1, (n+m.PerPage-1)/m.PerPage)
	lo := min((m.Page-1)*m.PerPage, n)
	hi := min(lo+m.PerPage, n)
	return m, lo, hi, nil
}

// pageOf answers a paginated list.
func pageOf[T any](w http.ResponseWriter, r *http.Request, items []T) {
	m, lo, hi, err := apiPage(r.URL.Query(), len(items))
	if err != nil {
		apiFail(w, r, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	data := items[lo:hi]
	if data == nil {
		data = []T{}
	}
	writeAPI(w, r, http.StatusOK, listResponse{Data: data, Meta: m})
}

// --- authentication and rate limit ---------------------------------------

type apiCall struct {
	token store.APIToken
}

type apiHandlerFunc func(w http.ResponseWriter, r *http.Request, c *apiCall)

func (s *Server) bearer(scope string, h apiHandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ts, ok := s.Store.(store.TokenStore)
		if !ok {
			apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "ce stockage ne gère pas les jetons d'API")
			return
		}
		if !s.limiter.allow("ip:"+s.clientIP(r), s.Now()) {
			tooMany(w, r)
			return
		}
		raw, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		id, secret, parsed := store.ParseToken(strings.TrimSpace(raw))
		if !found || !parsed {
			unauthorized(w, r, "jeton Bearer absent ou mal formé")
			return
		}
		t, err := ts.TokenByID(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) || err == nil && !t.Matches(secret) {
			unauthorized(w, r, "jeton invalide")
			return
		}
		if err != nil {
			s.Logf("api: token lookup: %v", err)
			apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "jetons indisponibles")
			return
		}
		if !t.Active(s.Now()) {
			unauthorized(w, r, "jeton révoqué ou expiré")
			return
		}
		if scope != "" && !t.Has(scope) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="Cairn", error="insufficient_scope", scope="`+scope+`"`)
			apiFail(w, r, http.StatusForbidden, "insufficient_scope", "ce jeton n'a pas le droit "+scope)
			return
		}
		if !s.limiter.allow("tok:"+t.ID, s.Now()) {
			tooMany(w, r)
			return
		}
		h(w, r, &apiCall{token: t})
	})
}

func unauthorized(w http.ResponseWriter, r *http.Request, msg string) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="Cairn"`)
	apiFail(w, r, http.StatusUnauthorized, "unauthorized", msg)
}

func tooMany(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Retry-After", "1")
	apiFail(w, r, http.StatusTooManyRequests, "rate_limited", "trop de requêtes, ralentis")
}

// clientIP is the TCP peer. Behind the reverse proxy it is the address the
// proxy itself added, the last of X-Forwarded-For: those before it come
// from the client and can be forged.
func (s *Server) clientIP(r *http.Request) string {
	if s.BehindTLSProxy {
		hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		if ip, err := netip.ParseAddr(strings.TrimSpace(hops[len(hops)-1])); err == nil {
			return ip.Unmap().String()
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// limiter is a token bucket per key: rate per second, burst capacity.
type limiter struct {
	mu      sync.Mutex
	rate    float64
	burst   float64
	buckets map[string]*bucket
}

type bucket struct {
	tokens float64
	last   time.Time
}

func newLimiter(rate, burst float64) *limiter {
	return &limiter{rate: rate, burst: burst, buckets: map[string]*bucket{}}
}

func (l *limiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buckets) > 10000 {
		for k, b := range l.buckets {
			if now.Sub(b.last) > 10*time.Minute {
				delete(l.buckets, k)
			}
		}
	}
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.rate)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// --- handler ---------------------------------------------------------------

func (s *Server) apiHandler() http.Handler {
	mux := http.NewServeMux()
	for _, rt := range s.apiRoutes() {
		pattern := rt.method() + " " + rt.Path
		if rt.Public {
			h := rt.Handler
			mux.Handle(pattern, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h(w, r, nil) }))
			continue
		}
		mux.Handle(pattern, s.bearer(rt.Scope, rt.Handler))
	}
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			apiFail(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "méthode non permise sur cette route, voir /api/v1/openapi.json")
			return
		}
		apiFail(w, r, http.StatusNotFound, "not_found", "route inconnue, voir /api/v1/openapi.json")
	})
	return mux
}

// apiIndex loads the inventory for an API call.
func (s *Server) apiIndex(w http.ResponseWriter, r *http.Request) (*index, snapshotInfo, bool) {
	inv, info, err := s.loadInventory(r.Context())
	if err != nil {
		s.Logf("api: %s: %v", r.URL.Path, err)
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "inventaire indisponible")
		return nil, info, false
	}
	return newIndex(inv), info, true
}

// --- output types ------------------------------------------------------------

type customerOut struct {
	core.Customer
	Services       int `json:"services"`
	ActiveServices int `json:"active_services"`
	LinkedServers  int `json:"linked_servers"`
	Findings       int `json:"findings"`
}

type serviceOut struct {
	core.Service
	Customer   *core.SourceRef `json:"customer,omitempty"`
	Server     *core.SourceRef `json:"server,omitempty"`
	LinkMethod string          `json:"link_method,omitempty"`
	LinkSafe   bool            `json:"link_safe"`
	Findings   []string        `json:"findings"`
}

type serverOut struct {
	core.Server
	Node       *core.SourceRef `json:"node,omitempty"`
	Service    *core.SourceRef `json:"service,omitempty"`
	LinkMethod string          `json:"link_method,omitempty"`
	LinkSafe   bool            `json:"link_safe"`
	Findings   []string        `json:"findings"`
}

type nodeOut struct {
	core.Node
	Kind        core.Kind      `json:"kind"`
	Servers     int            `json:"servers"`
	UsagePct    int            `json:"usage_pct"`
	MonthlyCost *finance.Cents `json:"monthly_cost,omitempty"` // finance scope only
	License     *finance.Cents `json:"license,omitempty"`      // finance scope only
	Findings    []string       `json:"findings"`
}

type dnsOut struct {
	core.IPRecord
	Findings []string `json:"findings"`
}

type findingOut struct {
	drift.Finding
	Rule string `json:"rule"`
}

func codes(fs []drift.Finding) []string {
	out := []string{}
	for _, f := range fs {
		out = append(out, f.Code)
	}
	return out
}

func (ix *index) serviceOut(row serviceRow) serviceOut {
	o := serviceOut{Service: row.Service, Findings: codes(ix.findings[row.Ref.String()])}
	if row.Customer != nil {
		ref := row.Customer.Ref
		o.Customer = &ref
	}
	if row.Link != nil {
		srv := row.Link.Server
		o.Server, o.LinkMethod, o.LinkSafe = &srv, row.Link.Method, row.Link.Safe()
	}
	return o
}

func (ix *index) serverOut(row serverRow) serverOut {
	o := serverOut{Server: row.Server, Findings: codes(ix.findings[row.Ref.String()])}
	if row.Node != nil {
		ref := row.Node.Ref
		o.Node = &ref
	}
	if row.Link != nil {
		svc := row.Link.Service
		o.Service, o.LinkMethod, o.LinkSafe = &svc, row.Link.Method, row.Link.Safe()
	}
	return o
}

func (ix *index) customerOut(c core.Customer) customerOut {
	row := ix.customerRow(c)
	return customerOut{Customer: c, Services: row.Services, ActiveServices: row.Active, LinkedServers: row.Servers, Findings: row.Issues}
}

func findingsOut(fs []drift.Finding) []findingOut {
	out := make([]findingOut, len(fs))
	for i, f := range fs {
		out[i] = findingOut{Finding: f, Rule: ruleTextFR[f.Code]}
	}
	return out
}

func mapSlice[T, U any](in []T, f func(T) U) []U {
	out := make([]U, len(in))
	for i, v := range in {
		out[i] = f(v)
	}
	return out
}

// --- handlers -------------------------------------------------------------

type statusOut struct {
	Version   string          `json:"version"`
	Time      time.Time       `json:"time"`
	Inventory inventoryStatus `json:"inventory"`
	Token     tokenOut        `json:"token"`
}

type inventoryStatus struct {
	Present     bool                `json:"present"`
	CollectedAt *time.Time          `json:"collected_at,omitempty"`
	AgeSeconds  int64               `json:"age_seconds"`
	Stale       bool                `json:"stale"`
	Sources     []core.SourceInfo   `json:"sources"`
	Errors      []core.CollectError `json:"errors"`
}

type tokenOut struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Scopes []string `json:"scopes"`
}

func (s *Server) apiStatus(w http.ResponseWriter, r *http.Request, c *apiCall) {
	ix, snap, ok := s.apiIndex(w, r)
	if !ok {
		return
	}
	st := inventoryStatus{Present: snap.Present, Stale: snap.Stale, Sources: nonNil(ix.inv.Sources), Errors: nonNil(ix.inv.Errors)}
	if snap.Present {
		at := snap.At
		st.CollectedAt = &at
		st.AgeSeconds = int64(s.Now().Sub(at).Seconds())
	}
	writeAPI(w, r, http.StatusOK, statusOut{Version: s.Version, Time: s.Now().UTC(), Inventory: st,
		Token: tokenOut{ID: c.token.ID, Name: c.token.Name, Scopes: c.token.Scopes}})
}

func nonNil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

type statsOut struct {
	core.Stats
	Findings map[drift.Severity]int `json:"findings"`
}

func (s *Server) apiStats(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	ix, _, ok := s.apiIndex(w, r)
	if !ok {
		return
	}
	writeAPI(w, r, http.StatusOK, statsOut{Stats: core.ComputeStats(ix.inv), Findings: ix.drift.Counts})
}

func (s *Server) apiCustomers(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	if ix, _, ok := s.apiIndex(w, r); ok {
		pageOf(w, r, mapSlice(ix.findCustomers(r.URL.Query()), ix.customerOut))
	}
}

type customerDetail struct {
	customerOut
	ServiceList []serviceOut `json:"service_list"`
	FindingList []findingOut `json:"finding_list"`
}

func (s *Server) apiCustomer(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	ix, _, ok := s.apiIndex(w, r)
	if !ok {
		return
	}
	c, found := ix.customers[r.PathValue("ref")]
	if !found {
		apiFail(w, r, http.StatusNotFound, "not_found", "client absent du dernier inventaire")
		return
	}
	d := customerDetail{customerOut: ix.customerOut(c), ServiceList: []serviceOut{}}
	var fs []drift.Finding
	for _, sv := range ix.customerServices(c) {
		d.ServiceList = append(d.ServiceList, ix.serviceOut(ix.serviceRow(sv)))
		fs = append(fs, ix.findings[sv.Ref.String()]...)
	}
	d.FindingList = findingsOut(fs)
	writeAPI(w, r, http.StatusOK, d)
}

func (s *Server) apiServices(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	if ix, _, ok := s.apiIndex(w, r); ok {
		pageOf(w, r, mapSlice(ix.findServices(r.URL.Query()), ix.serviceOut))
	}
}

type serviceDetail struct {
	serviceOut
	FindingList []findingOut `json:"finding_list"`
}

func (s *Server) apiService(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	ix, _, ok := s.apiIndex(w, r)
	if !ok {
		return
	}
	sv, found := ix.services[r.PathValue("ref")]
	if !found {
		apiFail(w, r, http.StatusNotFound, "not_found", "service absent du dernier inventaire")
		return
	}
	writeAPI(w, r, http.StatusOK, serviceDetail{serviceOut: ix.serviceOut(ix.serviceRow(sv)), FindingList: findingsOut(ix.findings[sv.Ref.String()])})
}

func (s *Server) apiServers(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	if ix, _, ok := s.apiIndex(w, r); ok {
		pageOf(w, r, mapSlice(ix.findServers(r.URL.Query()), ix.serverOut))
	}
}

type serverDetail struct {
	serverOut
	FindingList []findingOut `json:"finding_list"`
}

func (s *Server) apiServer(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	ix, _, ok := s.apiIndex(w, r)
	if !ok {
		return
	}
	sv, found := ix.servers[r.PathValue("ref")]
	if !found {
		apiFail(w, r, http.StatusNotFound, "not_found", "serveur absent du dernier inventaire")
		return
	}
	writeAPI(w, r, http.StatusOK, serverDetail{serverOut: ix.serverOut(ix.serverRow(sv)), FindingList: findingsOut(ix.findings[sv.Ref.String()])})
}

func (s *Server) apiNodes(w http.ResponseWriter, r *http.Request, c *apiCall) {
	ix, _, ok := s.apiIndex(w, r)
	if !ok {
		return
	}
	costs := map[string]finance.NodeCost{}
	if c.token.Has(store.PermFinance) {
		if settings, err := s.settings(); err == nil && settings != nil {
			for _, n := range settings.Nodes {
				if n.Inventory != "" {
					costs[n.Inventory] = n
				}
			}
		}
	}
	perNode := map[string]int{}
	for _, sv := range ix.inv.Servers {
		if n := ix.nodeOf(sv); n != nil {
			perNode[n.Ref.String()]++
		}
	}
	kind := r.URL.Query().Get("kind")
	out := []nodeOut{}
	for _, n := range ix.inv.Nodes {
		k := ix.kinds[n.Ref.Instance]
		if kind != "" && string(k) != kind {
			continue
		}
		o := nodeOut{Node: n, Kind: k, Servers: perNode[n.Ref.String()], UsagePct: pct(n.AllocationsUsed, n.AllocationsTotal), Findings: codes(ix.findings[n.Ref.String()])}
		if cost, ok := costs[n.Ref.String()]; ok {
			m, l := cost.Monthly(), cost.License
			o.MonthlyCost, o.License = &m, &l
		}
		out = append(out, o)
	}
	pageOf(w, r, out)
}

func (s *Server) apiVMs(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	if ix, _, ok := s.apiIndex(w, r); ok {
		pageOf(w, r, ix.findVMs(r.URL.Query()))
	}
}

func (s *Server) apiZones(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	if ix, _, ok := s.apiIndex(w, r); ok {
		pageOf(w, r, ix.inv.Zones)
	}
}

func (s *Server) apiTunnels(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	if ix, _, ok := s.apiIndex(w, r); ok {
		pageOf(w, r, ix.inv.Tunnels)
	}
}

func (s *Server) apiDNS(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	if ix, _, ok := s.apiIndex(w, r); ok {
		pageOf(w, r, mapSlice(ix.findDNS(r.URL.Query()), func(d dnsRow) dnsOut {
			return dnsOut{IPRecord: d.IPRecord, Findings: codes(ix.findings[d.Ref.String()])}
		}))
	}
}

type driftOut struct {
	Data         []findingOut           `json:"data"`
	Meta         listMeta               `json:"meta"`
	Counts       map[drift.Severity]int `json:"counts"`
	NotEvaluated []drift.Skipped        `json:"not_evaluated"`
}

func (s *Server) apiDrift(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	ix, _, ok := s.apiIndex(w, r)
	if !ok {
		return
	}
	fs := findingsOut(ix.findFindings(r.URL.Query()))
	m, lo, hi, err := apiPage(r.URL.Query(), len(fs))
	if err != nil {
		apiFail(w, r, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	writeAPI(w, r, http.StatusOK, driftOut{Data: fs[lo:hi], Meta: m, Counts: ix.drift.Counts, NotEvaluated: nonNil(ix.drift.NotEvaluated)})
}

type ruleOut struct {
	Code      string         `json:"code"`
	Severity  drift.Severity `json:"severity"`
	Rule      string         `json:"rule"`
	Findings  int            `json:"findings"`
	Evaluated bool           `json:"evaluated"`
	Reason    string         `json:"reason,omitempty"`
}

func (s *Server) apiRules(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	ix, _, ok := s.apiIndex(w, r)
	if !ok {
		return
	}
	per := map[string]int{}
	for _, f := range ix.drift.Findings {
		per[f.Code]++
	}
	skipped := map[string]string{}
	for _, sk := range ix.drift.NotEvaluated {
		skipped[sk.Code] = sk.Reason
	}
	out := []ruleOut{}
	for _, rule := range drift.Rules {
		_, sk := skipped[rule.Code]
		out = append(out, ruleOut{Code: rule.Code, Severity: rule.Severity, Rule: ruleTextFR[rule.Code], Findings: per[rule.Code], Evaluated: !sk, Reason: skipped[rule.Code]})
	}
	pageOf(w, r, out)
}

func (s *Server) apiAudit(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	qv := r.URL.Query()
	f := store.AuditFilter{Target: strings.TrimSpace(qv.Get("target")), Limit: 5000}
	if v := qv.Get("since"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			apiFail(w, r, http.StatusBadRequest, "bad_request", "since doit être au format RFC 3339, ex. 2026-12-01T00:00:00Z")
			return
		}
		f.Since = t
	}
	events, err := s.Store.ListAudit(r.Context(), f)
	if err != nil {
		s.Logf("api: audit: %v", err)
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "journal indisponible")
		return
	}
	if step := qv.Get("step"); step != "" {
		kept := events[:0]
		for _, e := range events {
			if string(e.Step) == step {
				kept = append(kept, e)
			}
		}
		events = kept
	}
	pageOf(w, r, events)
}

// --- finance --------------------------------------------------------------

func (s *Server) apiFinanceInputs(w http.ResponseWriter, r *http.Request) (*finance.Settings, []finance.Entry, bool) {
	ls, ok := s.ledgerStore()
	if !ok {
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "ce stockage ne gère pas le livre de recettes")
		return nil, nil, false
	}
	settings, err := s.settings()
	if err != nil {
		apiFail(w, r, http.StatusConflict, "finance_invalid", "la configuration des finances est invalide : "+err.Error())
		return nil, nil, false
	}
	if settings == nil {
		apiFail(w, r, http.StatusConflict, "finance_not_configured", "finances non réglées : remplis Réglages, Configuration, Finances dans la console")
		return nil, nil, false
	}
	entries, err := ls.Entries(r.Context(), finance.EntryFilter{})
	if err != nil {
		s.Logf("api: ledger: %v", err)
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "livre de recettes indisponible")
		return nil, nil, false
	}
	return settings, entries, true
}

type reportOut struct {
	finance.Report
	From string    `json:"from"`
	To   string    `json:"to"`
	CFE  []cfeLine `json:"cfe"`
}

func (s *Server) apiReport(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	settings, entries, ok := s.apiFinanceInputs(w, r)
	if !ok {
		return
	}
	f, err := s.financeFilter(r)
	if err == nil {
		err = checkFilter(settings, f)
	}
	if err != nil {
		apiFail(w, r, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	rep := finance.BuildReport(entries, settings, f)
	out := reportOut{Report: rep, From: f.From.Format("2006-01"), To: f.To.Format("2006-01"), CFE: []cfeLine{}}
	if f.Node == "" && f.Offer == "" && f.Source == "" && f.Category == "" {
		yearly := finance.YearlyTurnover(entries)
		for y := f.From.Year(); y <= f.To.Year(); y++ {
			a, note := finance.CFEAnnual(settings, y, yearly)
			out.CFE = append(out.CFE, cfeLine{Year: y, Amount: a, Note: note})
		}
	}
	if out.Rows == nil {
		out.Rows = []finance.MonthRow{}
	}
	writeAPI(w, r, http.StatusOK, out)
}

func (s *Server) apiLedger(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	ls, ok := s.ledgerStore()
	if !ok {
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "ce stockage ne gère pas le livre de recettes")
		return
	}
	f, q, err := s.ledgerQuery(r)
	if err != nil {
		apiFail(w, r, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	entries, err := ls.Entries(r.Context(), f)
	if err != nil {
		s.Logf("api: ledger: %v", err)
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "livre de recettes indisponible")
		return
	}
	entries = filterEntries(entries, q)
	finance.SortBook(entries)
	pageOf(w, r, entries)
}

type verifyOut struct {
	OK      bool   `json:"ok"`
	Entries int    `json:"entries"`
	Error   string `json:"error,omitempty"`
}

func (s *Server) apiVerify(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	ls, ok := s.ledgerStore()
	if !ok {
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "ce stockage ne gère pas le livre de recettes")
		return
	}
	all, err := ls.Entries(r.Context(), finance.EntryFilter{})
	if err != nil {
		s.Logf("api: ledger: %v", err)
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "livre de recettes indisponible")
		return
	}
	out := verifyOut{OK: true, Entries: len(all)}
	if err := finance.Verify(all); err != nil {
		out.OK, out.Error = false, err.Error()
	}
	writeAPI(w, r, http.StatusOK, out)
}
