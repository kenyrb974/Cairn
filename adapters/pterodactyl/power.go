package pterodactyl

import (
	"context"
	"fmt"
	"net/url"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// The Application API cannot start or stop a server: only the Client API
// can, with a client key (ptlc_ on Pterodactyl, pacc_ on Pelican). The key
// of an administrator reaches every server.

// AllowPower gives the adapter the client key it needs to restart servers.
func (a *Adapter) AllowPower(clientToken, caFile string) error {
	c := httpx.New(map[string]string{
		"Authorization": "Bearer " + clientToken,
		"Accept":        "application/json",
	})
	if caFile != "" {
		if err := c.WithCAFile(caFile); err != nil {
			return fmt.Errorf("%s %q: %w", a.system, a.name, err)
		}
	}
	a.power = c
	return nil
}

func (a *Adapter) clientURL(srv core.Server, path string) (string, error) {
	if a.power == nil {
		return "", core.ErrNoPower
	}
	if srv.UUID == "" {
		return "", fmt.Errorf("server %s has no uuid", srv.Ref)
	}
	return a.baseURL + "/api/client/servers/" + url.PathEscape(srv.UUID) + path, nil
}

// CheckPower: GET /api/client/account. A panel that does not say whether
// the account is an administrator gets the benefit of the doubt.
func (a *Adapter) CheckPower(ctx context.Context) error {
	if a.power == nil {
		return core.ErrNoPower
	}
	var out struct {
		Attributes struct {
			Admin *bool `json:"admin"`
		} `json:"attributes"`
	}
	if err := a.power.GetJSON(ctx, a.baseURL+"/api/client/account", &out); err != nil {
		return err
	}
	if out.Attributes.Admin != nil && !*out.Attributes.Admin {
		return core.ErrPowerKey
	}
	return nil
}

// PowerState: GET /api/client/servers/{uuid}/resources. The panel keeps
// the answer for up to 20 seconds.
func (a *Adapter) PowerState(ctx context.Context, srv core.Server) (core.PowerState, error) {
	u, err := a.clientURL(srv, "/resources")
	if err != nil {
		return core.PowerState{}, err
	}
	var out struct {
		Attributes struct {
			State     string `json:"current_state"`
			Resources struct {
				Uptime int64 `json:"uptime"` // milliseconds
			} `json:"resources"`
		} `json:"attributes"`
	}
	if err := a.power.GetJSON(ctx, u, &out); err != nil {
		return core.PowerState{}, err
	}
	return core.PowerState{State: out.Attributes.State, Uptime: time.Duration(out.Attributes.Resources.Uptime) * time.Millisecond}, nil
}

// Restart: POST /api/client/servers/{uuid}/power (204). The panel answers
// as soon as the node has the order, before the server has stopped. A
// server that is off is started.
func (a *Adapter) Restart(ctx context.Context, srv core.Server) error {
	u, err := a.clientURL(srv, "/power")
	if err != nil {
		return err
	}
	return a.power.Post(ctx, u, map[string]string{"signal": "restart"}, nil)
}
