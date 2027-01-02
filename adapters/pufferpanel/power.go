package pufferpanel

import (
	"context"
	"net/url"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// Server re-reads one server: GET /api/servers/{id}. The answer has no right
// node id, so none is given.
func (a *Adapter) Server(ctx context.Context, id string) (core.Server, error) {
	token, err := a.signIn(ctx)
	if err != nil {
		return core.Server{}, err
	}
	var out struct {
		Server *server `json:"server"`
	}
	if err := a.get(ctx, token, "/api/servers/"+url.PathEscape(id), &out); err != nil {
		return core.Server{}, err
	}
	if out.Server == nil || out.Server.ID != id {
		return core.Server{}, httpx.ErrNoList
	}
	return a.toServer(*out.Server), nil
}

// PowerState: GET /api/servers/{id}/status. It never says since when.
func (a *Adapter) PowerState(ctx context.Context, srv core.Server) (core.PowerState, error) {
	token, err := a.signIn(ctx)
	if err != nil {
		return core.PowerState{}, err
	}
	var out struct {
		Running    *bool `json:"running"`
		Installing bool  `json:"installing"`
	}
	if err := a.get(ctx, token, "/api/servers/"+url.PathEscape(srv.Ref.ID)+"/status", &out); err != nil {
		return core.PowerState{}, err
	}
	st := core.PowerState{State: "offline", NoUptime: true}
	switch {
	case out.Running == nil:
		return core.PowerState{}, httpx.ErrNoList
	case out.Installing:
		st.State = "installing"
	case *out.Running:
		st.State = "running"
	}
	return st, nil
}

// Restart: POST /api/servers/{id}/restart?wait=true (204), which answers once
// the server has stopped and started again. The panel gives it a minute to
// stop, and starts a server that is off.
func (a *Adapter) Restart(ctx context.Context, srv core.Server) error {
	token, err := a.signIn(ctx)
	if err != nil {
		// Nothing was asked: a panel in trouble here is no unknown outcome.
		return &core.Refusal{Reason: err.Error()}
	}
	patient := *a.http.HTTP
	patient.Timeout = 0 // ctx says how long
	c := &httpx.Client{HTTP: &patient, Headers: map[string]string{"Accept": "application/json", "Authorization": "Bearer " + token}}
	return c.Post(ctx, a.baseURL+"/api/servers/"+url.PathEscape(srv.Ref.ID)+"/restart?wait=true", nil, nil)
}
