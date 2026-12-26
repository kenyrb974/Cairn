package pterodactyl

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// BackupAdapter lists the backups of every server through the Client API
// (the Application API does not expose backups). Read-only: GET only.
//
// It needs a client API key (ptlc_...) of an administrator account, so
// that ?type=admin-all returns every server, with the backup.read
// permission. With a regular account only that account's servers are
// listed.
type BackupAdapter struct {
	*Adapter
	link   string
	maxAge time.Duration
}

// MaxBackups bounds one listing.
const MaxBackups = 50000

// NewBackups builds the adapter. system is "pterodactyl" or "pelican";
// link names the panel source whose servers these are (optional: backups
// are matched by server uuid). caFile is the same as in New.
func NewBackups(name, system, baseURL, token, caFile, link string, maxAge time.Duration) (*BackupAdapter, error) {
	a, err := New(name, system, baseURL, token, caFile)
	if err != nil {
		return nil, err
	}
	return &BackupAdapter{Adapter: a, link: link, maxAge: maxAge}, nil
}

func (b *BackupAdapter) WithClient(c *httpx.Client) *BackupAdapter { b.http = c; return b }
func (b *BackupAdapter) System() string                            { return b.system + "-backups" }
func (b *BackupAdapter) Kind() core.Kind                           { return core.KindBackup }
func (b *BackupAdapter) MaxAge() time.Duration                     { return b.maxAge }

// Unread is the warning of a panel that keeps the backups of some servers to
// itself. It answers 409 for a server that is suspended, being installed or
// moved, or on a node under maintenance.
const Unread = "sauvegardes non lues pour certains serveurs : le panel les refuse pour un serveur suspendu, en installation ou en maintenance"

type clientServer struct {
	Identifier string `json:"identifier"`
	InternalID int    `json:"internal_id"`
	UUID       string `json:"uuid"`
	Name       string `json:"name"`
}

type backup struct {
	UUID         string     `json:"uuid"`
	Name         string     `json:"name"`
	IsSuccessful bool       `json:"is_successful"`
	IsLocked     bool       `json:"is_locked"`
	Bytes        int64      `json:"bytes"`
	CreatedAt    time.Time  `json:"created_at"`
	CompletedAt  *time.Time `json:"completed_at"`
}

func (b *BackupAdapter) Collect(ctx context.Context) (*core.Partial, error) {
	servers, err := fetchAll[clientServer](ctx, b.Adapter, "/api/client", url.Values{"type": {"admin-all"}})
	if err != nil {
		return nil, fmt.Errorf("servers: %w", err)
	}
	if len(servers) == 0 {
		// Not an administrator key: admin-all is empty, list own servers.
		if servers, err = fetchAll[clientServer](ctx, b.Adapter, "/api/client", nil); err != nil {
			return nil, fmt.Errorf("servers: %w", err)
		}
	}
	p := &core.Partial{}
	for _, s := range servers {
		if !validIdentifier(s.Identifier) {
			return nil, fmt.Errorf("server %q: invalid identifier", s.Name)
		}
		hint := core.BackupHint{Kind: core.HintServerUUID, ID: strings.ToLower(s.UUID), Instance: b.link}
		list, err := fetchAll[backup](ctx, b.Adapter, "/api/client/servers/"+s.Identifier+"/backups", nil)
		var se *httpx.StatusError
		if errors.As(err, &se) && se.Code == http.StatusConflict {
			p.UnreadBackups = append(p.UnreadBackups, hint)
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("server %s backups: %w", s.Identifier, err)
		}
		for _, bk := range list {
			if len(p.Backups) >= MaxBackups {
				return nil, fmt.Errorf("more than %d backups", MaxBackups)
			}
			status := core.BackupOK
			switch {
			case bk.CompletedAt == nil:
				status = core.BackupRunning
			case !bk.IsSuccessful:
				status = core.BackupFailed
			}
			p.Backups = append(p.Backups, core.Backup{
				Ref:       core.SourceRef{System: b.System(), Instance: b.name, ID: bk.UUID},
				Name:      bk.Name,
				Location:  s.Name + " (" + s.Identifier + ")",
				Size:      bk.Bytes,
				CreatedAt: bk.CreatedAt.UTC(),
				Status:    status,
				Protected: bk.IsLocked,
				Hint:      hint,
			})
		}
	}
	if len(p.UnreadBackups) > 0 {
		p.Warnings = append(p.Warnings, Unread)
	}
	return p, nil
}

// validIdentifier keeps the identifier safe to put in a path.
func validIdentifier(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}
