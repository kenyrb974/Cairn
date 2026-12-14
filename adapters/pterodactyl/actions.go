package pterodactyl

import (
	"context"
	"fmt"
	"strconv"

	"github.com/kenyrb974/cairn/internal/core"
)

// Server re-reads one server: GET /api/application/servers/{id}.
func (a *Adapter) Server(ctx context.Context, id string) (core.Server, error) {
	if _, err := strconv.Atoi(id); err != nil {
		return core.Server{}, fmt.Errorf("invalid server id %q", id)
	}
	var one struct {
		Attributes server `json:"attributes"`
	}
	if err := a.http.GetJSON(ctx, a.baseURL+"/api/application/servers/"+id+"?include=allocations,user", &one); err != nil {
		return core.Server{}, err
	}
	return a.toServer(one.Attributes), nil
}

// Suspend: POST /api/application/servers/{id}/suspend (204).
func (a *Adapter) Suspend(ctx context.Context, id string) error { return a.post(ctx, id, "suspend") }

// Unsuspend: POST /api/application/servers/{id}/unsuspend (204).
func (a *Adapter) Unsuspend(ctx context.Context, id string) error {
	return a.post(ctx, id, "unsuspend")
}

func (a *Adapter) post(ctx context.Context, id, verb string) error {
	if _, err := strconv.Atoi(id); err != nil {
		return fmt.Errorf("invalid server id %q", id)
	}
	return a.http.Post(ctx, a.baseURL+"/api/application/servers/"+id+"/"+verb, nil, nil)
}
