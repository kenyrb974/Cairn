package clientxcms

import (
	"context"
	"fmt"
	"net/url"
	"strconv"

	"github.com/kenyrb974/cairn/internal/core"
)

// Service re-reads one service. The show endpoint returns a one-item
// paginator, so the list endpoint with filter[id] is used: same shape as
// the inventory, already covered by the contract tests.
func (a *Adapter) Service(ctx context.Context, id string) (core.Service, error) {
	if _, err := strconv.Atoi(id); err != nil {
		return core.Service{}, fmt.Errorf("invalid service id %q", id)
	}
	q := url.Values{"filter[id]": {id}, "include": {"customer"}}
	var pg page[service]
	if err := a.http.GetJSON(ctx, a.baseURL+"/api/application/services?"+q.Encode(), &pg); err != nil {
		return core.Service{}, err
	}
	for _, s := range pg.Data {
		if strconv.Itoa(s.ID) == id {
			return a.toService(s, nil)
		}
	}
	return core.Service{}, fmt.Errorf("service %s not found", id)
}

// Suspend: POST /api/application/services/{id}/suspend. The response is
// not trusted: the caller re-reads the service to check its status.
func (a *Adapter) Suspend(ctx context.Context, id string) error {
	return a.post(ctx, id, "suspend", map[string]string{"reason": "Suspended from Cairn"})
}

// Unsuspend: POST /api/application/services/{id}/unsuspend.
func (a *Adapter) Unsuspend(ctx context.Context, id string) error {
	return a.post(ctx, id, "unsuspend", nil)
}

func (a *Adapter) post(ctx context.Context, id, verb string, body any) error {
	if _, err := strconv.Atoi(id); err != nil {
		return fmt.Errorf("invalid service id %q", id)
	}
	return a.http.Post(ctx, a.baseURL+"/api/application/services/"+id+"/"+verb, body, nil)
}
