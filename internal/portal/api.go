package portal

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// The client API: JSON under /api/v1. It reads, and does what the pages do
// (see apiactions.go) when the token was given that right. A token belongs to one
// access, so to one customer, and never opens more than that access does
// at the time of the call. Routes and fields are in docs/PORTAL.md.

type apiCall struct {
	access tenant.Access // what the token leaves of full
	full   tenant.Access
	set    tenant.Settings
	token  string // id
	view   *tenant.View
}

type apiMeta struct {
	CollectedAt time.Time `json:"collected_at"`
	Partial     bool      `json:"partial"`
	Unavailable []string  `json:"unavailable,omitempty"` // what Cairn does not measure
}

type apiServer struct {
	Name      string   `json:"name"`
	Suspended bool     `json:"suspended"`
	Addresses []string `json:"addresses"`
	PanelURL  string   `json:"panel_url,omitempty"`
	VPS       string   `json:"vps,omitempty"` // "on" or "off"; absent for the server of a panel
}

type apiService struct {
	ID      string     `json:"id"`
	Name    string     `json:"name"`
	Product string     `json:"product,omitempty"`
	Status  string     `json:"status"`
	DueDate *time.Time `json:"due_date"`
	Server  *apiServer `json:"server"`
	Hosts   []string   `json:"hosts"`
}

type apiBackup struct {
	ID        string    `json:"id,omitempty"` // "" when only the hoster can use it
	Service   string    `json:"service"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	Size      int64     `json:"size"`
	Status    string    `json:"status"`
	Verified  string    `json:"verified,omitempty"`
	Protected bool      `json:"protected,omitempty"`
}

type apiProtection struct {
	Service string    `json:"service"`
	Hosts   []apiHost `json:"hosts"`
	Backups struct {
		Known  bool       `json:"known"`
		Late   bool       `json:"late"`
		LastOK *time.Time `json:"last_ok"`
	} `json:"backups"`
}

type apiHost struct {
	Name          string `json:"name"`
	AddressHidden bool   `json:"address_hidden"`
}

type apiNotice struct {
	Kind string    `json:"kind"`
	Tone string    `json:"tone"`
	Text string    `json:"text"`
	Body string    `json:"body,omitempty"`
	At   time.Time `json:"at,omitzero"`
	// Services an incident or a maintenance reaches.
	Services []string `json:"services,omitempty"`
}

type apiStats struct {
	Services       int        `json:"services"`
	ActiveServices int        `json:"active_services"`
	NextDue        *time.Time `json:"next_due"`
	Backups        int        `json:"backups"`
	BackupBytes    int64      `json:"backup_bytes"`
}

func toAPI(sv tenant.Service) apiService {
	out := apiService{ID: sv.ID, Name: sv.Name, Product: sv.Product, Status: string(sv.Status), Hosts: []string{}}
	if !sv.Due.IsZero() {
		out.DueDate = &sv.Due
	}
	if sv.Server != nil {
		out.Server = &apiServer{Name: sv.Server.Name, Suspended: sv.Server.Suspended, Addresses: append([]string{}, sv.Server.Addresses...), PanelURL: sv.Server.PanelURL, VPS: sv.Server.Machine}
	}
	for _, h := range sv.Hosts {
		out.Hosts = append(out.Hosts, h.Name)
	}
	return out
}

func (s *Server) api() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /api/v1/services", s.token(tenant.SecServices, func(w http.ResponseWriter, r *http.Request, c *apiCall) {
		out := []apiService{}
		for _, sv := range c.view.Services {
			out = append(out, toAPI(sv))
		}
		reply(w, c, out)
	}))
	mux.Handle("GET /api/v1/services/{id}", s.token(tenant.SecServices, func(w http.ResponseWriter, r *http.Request, c *apiCall) {
		sv, ok := c.view.Service(r.PathValue("id"))
		if !ok {
			refuse(w, http.StatusNotFound, "not_found", "unknown service")
			return
		}
		reply(w, c, toAPI(sv))
	}))
	mux.Handle("GET /api/v1/statistics", s.token(tenant.SecStatistics, func(w http.ResponseWriter, r *http.Request, c *apiCall) {
		st := statsOf(c.view.Services, s.Now())
		missing := unmeasured
		if usage := s.usageOf(r.Context(), c.access.Customer, c.view); len(usage) > 0 {
			missing = withoutCount(slices.Collect(maps.Values(usage))...) // the rest is on /services/{id}/usage
		}
		reply(w, c, apiStats{st.Total, st.Active, st.NextDue, st.Backups, st.BackupBytes}, missing...)
	}))
	mux.Handle("GET /api/v1/incidents", s.token(tenant.SecServices, s.apiIncidents))
	mux.Handle("GET /api/v1/history", s.token(tenant.SecHistory, s.apiHistory))
	mux.Handle("GET /api/v1/services/{id}/usage", s.token(tenant.SecStatistics, s.apiServiceUsage))
	mux.Handle("GET /api/v1/backups", s.token(tenant.SecBackups, func(w http.ResponseWriter, r *http.Request, c *apiCall) {
		out := []apiBackup{}
		for _, sv := range c.view.Services {
			for _, b := range sv.Backups.List {
				out = append(out, apiBackup{b.ID, sv.ID, b.Name, b.At, b.Size, string(b.Status), b.Verified, b.Protected})
			}
		}
		reply(w, c, out)
	}))
	mux.Handle("GET /api/v1/protections", s.token(tenant.SecProtections, func(w http.ResponseWriter, r *http.Request, c *apiCall) {
		out := []apiProtection{}
		for _, sv := range c.view.Services {
			p := apiProtection{Service: sv.ID, Hosts: []apiHost{}}
			for _, h := range sv.Hosts {
				p.Hosts = append(p.Hosts, apiHost{h.Name, h.Hidden})
			}
			p.Backups.Known, p.Backups.Late, p.Backups.LastOK = sv.Backups.Known, sv.Backups.Late, sv.Backups.LastOK
			out = append(out, p)
		}
		reply(w, c, out, "attacks")
	}))
	mux.Handle("GET /api/v1/notifications", s.token("", func(w http.ResponseWriter, r *http.Request, c *apiCall) {
		list, err := s.notices(r.Context(), &visit{set: c.set, access: c.access, view: c.view})
		if err != nil {
			s.Logf("portal api: notices: %v", err)
			refuse(w, http.StatusServiceUnavailable, "unavailable", "try again later")
			return
		}
		if !c.access.Owner && c.access.Can(tenant.SecPages) { // those of the pages this token opens
			list = append(list, s.extensionNotices(r.Context(), c.visit())...)
		}
		out := []apiNotice{}
		for _, n := range list {
			out = append(out, apiNotice{n.Kind, n.Tone, s.say(s.langOf(r), n.Text), s.say(s.langOf(r), n.Body), n.At, serviceIDs(n.Services)})
		}
		reply(w, c, out)
	}))
	s.apiActions(mux)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			refuse(w, http.StatusMethodNotAllowed, "method_not_allowed", "this route cannot be written")
			return
		}
		refuse(w, http.StatusNotFound, "not_found", "unknown route")
	})
	return mux
}

// token checks, on every call: the portal is open, the token is active,
// its access is still valid, and opens this section.
func (s *Server) token(section string, h func(http.ResponseWriter, *http.Request, *apiCall)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !found {
			w.Header().Set("WWW-Authenticate", `Bearer realm="Cairn"`)
			refuse(w, http.StatusUnauthorized, "unauthorized", "send a token: Authorization: Bearer cairnc_...")
			return
		}
		c, problem, err := s.call(r, strings.TrimSpace(raw))
		switch {
		case err != nil:
			s.Logf("portal api: %s: %v", r.Pattern, err)
			refuse(w, http.StatusServiceUnavailable, "unavailable", "try again later")
		case problem != 0:
			if problem == http.StatusTooManyRequests {
				w.Header().Set("Retry-After", "1")
				refuse(w, problem, "rate_limited", "too many calls, slow down")
				return
			}
			w.Header().Set("WWW-Authenticate", `Bearer realm="Cairn", error="invalid_token"`)
			refuse(w, problem, "unauthorized", "unknown, expired or revoked token")
		case section != "" && !c.access.Can(section):
			refuse(w, http.StatusForbidden, "insufficient_scope", "this token does not open "+section)
		case c.view == nil:
			refuse(w, http.StatusServiceUnavailable, "unavailable", "the customer file cannot be read right now")
		default:
			h(w, r, c)
		}
	})
}

func (s *Server) call(r *http.Request, raw string) (*apiCall, int, error) {
	ctx, now := r.Context(), s.Now()
	set, err := s.Store.PortalSettings(ctx)
	if err != nil {
		return nil, 0, err
	}
	t, err := s.Store.ClientTokenByHash(ctx, tenant.Hash(raw))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, 0, err
	}
	if err != nil || !set.Open || !t.Active(now) {
		return nil, http.StatusUnauthorized, nil
	}
	if !s.calls.Allow(t.ID, now) {
		return nil, http.StatusTooManyRequests, nil
	}
	if t.UsedAt == nil || now.Sub(*t.UsedAt) >= time.Hour {
		if err := s.Store.SetClientTokenUsed(ctx, t.ID, now.UTC().Truncate(time.Millisecond)); err != nil {
			s.Logf("portal: token: %v", err)
		}
	}
	a, err := s.Store.ClientAccess(ctx, t.Access)
	if errors.Is(err, store.ErrNotFound) {
		return nil, http.StatusUnauthorized, nil
	}
	if err != nil {
		return nil, 0, err
	}
	ok, err := tenant.Valid(ctx, s.Store, a, now)
	if err != nil {
		return nil, 0, err
	}
	if !ok || a.Account != t.Account {
		return nil, http.StatusUnauthorized, nil
	}
	c := &apiCall{access: t.Narrow(a), full: a, set: set, token: t.ID}
	ix, err := s.index(ctx, c.access.Customer)
	if err != nil {
		return nil, 0, err
	}
	if c.view, err = ix.View(c.access, now); err != nil && !errors.Is(err, tenant.ErrNoCustomer) {
		return nil, 0, err
	}
	return c, 0, nil
}

func reply(w http.ResponseWriter, c *apiCall, data any, unavailable ...string) {
	answer(w, http.StatusOK, c, data, unavailable...)
}

func answer(w http.ResponseWriter, code int, c *apiCall, data any, unavailable ...string) {
	write(w, code, map[string]any{"data": data, "meta": apiMeta{c.view.At, c.view.Partial, unavailable}})
}

func refuse(w http.ResponseWriter, code int, id, text string) {
	write(w, code, map[string]any{"error": map[string]string{"code": id, "message": text}})
}

func write(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
