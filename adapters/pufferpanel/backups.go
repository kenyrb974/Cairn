package pufferpanel

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// BackupAdapter lists the backups of every server. Read-only: GET only,
// besides the sign-in. The panel keeps a backup only once its node has made
// it, and gives no size: one that failed is not in the list.
type BackupAdapter struct {
	*Adapter
	link   string
	maxAge time.Duration
}

// maxBackups bounds one listing.
const maxBackups = 50000

// NewBackups builds the adapter. link names the panel source whose servers
// these are: needed only with several panels.
func NewBackups(name, baseURL, clientID, secret, caFile, link string, maxAge time.Duration) (*BackupAdapter, error) {
	a, err := New(name, baseURL, clientID, secret, caFile)
	if err != nil {
		return nil, err
	}
	return &BackupAdapter{Adapter: a, link: link, maxAge: maxAge}, nil
}

func (b *BackupAdapter) System() string        { return core.SystemPufferPanel + "-backups" }
func (b *BackupAdapter) Kind() core.Kind       { return core.KindBackup }
func (b *BackupAdapter) MaxAge() time.Duration { return b.maxAge }

type backup struct {
	ID        uint      `json:"id"` // unique in the panel
	Name      string    `json:"name"`
	FileName  string    `json:"fileName"`
	CreatedAt time.Time `json:"createdAt"`
}

func (b *BackupAdapter) Collect(ctx context.Context) (*core.Partial, error) {
	token, err := b.signIn(ctx)
	if err != nil {
		return nil, fmt.Errorf("sign in: %w", err)
	}
	servers, err := b.servers(ctx, token)
	if err != nil {
		return nil, fmt.Errorf("servers: %w", err)
	}
	lists, err := httpx.Each(ctx, len(servers), func(ctx context.Context, i int) ([]backup, error) {
		return b.backups(ctx, token, servers[i].ID)
	})
	if err != nil {
		return nil, err
	}
	p := &core.Partial{}
	for i, s := range servers {
		if len(p.Backups)+len(lists[i]) > maxBackups {
			return nil, fmt.Errorf("more than %d backups", maxBackups)
		}
		for _, x := range lists[i] {
			name := x.Name
			if name == "" {
				name = x.FileName
			}
			p.Backups = append(p.Backups, core.Backup{
				Ref:       core.SourceRef{System: b.System(), Instance: b.name, ID: strconv.FormatUint(uint64(x.ID), 10)},
				Name:      name,
				Location:  s.Name + " (" + s.ID + ")",
				CreatedAt: x.CreatedAt.UTC(),
				Status:    core.BackupOK,
				Hint:      core.BackupHint{Kind: core.HintServerID, ID: core.SystemPufferPanel + ":" + s.ID, Instance: b.link},
			})
		}
	}
	return p, nil
}

// backups: GET /api/servers/{id}/backup. Empty for a server deleted since the
// list was read.
func (b *BackupAdapter) backups(ctx context.Context, token, id string) ([]backup, error) {
	var out []backup
	err := b.get(ctx, token, "/api/servers/"+url.PathEscape(id)+"/backup", &out)
	if se := (*httpx.StatusError)(nil); errors.As(err, &se) && se.Code == http.StatusNotFound {
		return nil, nil
	}
	if err == nil {
		err = httpx.Listed(out)
	}
	if err != nil {
		return nil, fmt.Errorf("backups of server %q: %w", id, err)
	}
	for _, x := range out {
		if x.ID == 0 || x.CreatedAt.IsZero() {
			return nil, fmt.Errorf("backups of server %q: one without its number or its date", id)
		}
	}
	return out, nil
}
