// Package pbs lists backup snapshots of a Proxmox Backup Server.
// Read-only: only GET requests on /api2/json/admin/datastore.
//
// Use an API token with the DatastoreAudit role on /datastore (or on one
// datastore). Header: Authorization: PBSAPIToken=USER@REALM!TOKENID:SECRET
package pbs

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// MaxSnapshots bounds one listing.
const MaxSnapshots = 50000

type Options struct {
	Name, URL, Token, CAFile, Datastore, Link string
	MaxAge                                    time.Duration
}

type Adapter struct {
	o    Options
	base string
	http *httpx.Client
}

// New builds the adapter. token is "user@realm!tokenid:secret".
func New(o Options) (*Adapter, error) {
	if !strings.Contains(o.Token, "!") || !strings.Contains(o.Token, ":") {
		return nil, fmt.Errorf("pbs %q: token must look like user@realm!tokenid:secret", o.Name)
	}
	c := httpx.New(map[string]string{
		"Authorization": "PBSAPIToken=" + o.Token,
		"Accept":        "application/json",
	})
	if o.CAFile != "" {
		if err := c.WithCAFile(o.CAFile); err != nil {
			return nil, fmt.Errorf("pbs %q: %w", o.Name, err)
		}
	}
	return &Adapter{o: o, base: strings.TrimRight(o.URL, "/") + "/api2/json", http: c}, nil
}

func (a *Adapter) WithClient(c *httpx.Client) *Adapter { a.http = c; return a }
func (a *Adapter) Name() string                        { return a.o.Name }
func (a *Adapter) System() string                      { return "pbs" }
func (a *Adapter) Kind() core.Kind                     { return core.KindBackup }
func (a *Adapter) MaxAge() time.Duration               { return a.o.MaxAge }

type snapshot struct {
	Type         string `json:"backup-type"` // vm, ct, host
	ID           string `json:"backup-id"`
	Time         int64  `json:"backup-time"`
	Size         *int64 `json:"size"` // absent until the backup is finished
	Protected    bool   `json:"protected"`
	Comment      string `json:"comment"`
	Verification *struct {
		State string `json:"state"`
	} `json:"verification"`
	Files []struct {
		CryptMode string `json:"crypt-mode"`
	} `json:"files"`
}

func (a *Adapter) Collect(ctx context.Context) (*core.Partial, error) {
	stores := []string{a.o.Datastore}
	if a.o.Datastore == "" {
		var resp struct {
			Data []struct {
				Store string `json:"store"`
			} `json:"data"`
		}
		if err := a.http.GetJSON(ctx, a.base+"/admin/datastore", &resp); err != nil {
			return nil, fmt.Errorf("datastores: %w", err)
		}
		if err := httpx.Listed(resp.Data); err != nil {
			return nil, fmt.Errorf("datastores: %w", err)
		}
		if len(resp.Data) == 0 {
			// What a token without any right gets: its backups did not vanish.
			return nil, errors.New("no datastore can be read: the token needs DatastoreAudit on /datastore")
		}
		stores = stores[:0]
		for _, d := range resp.Data {
			stores = append(stores, d.Store)
		}
	}
	p := &core.Partial{}
	for _, store := range stores {
		names, err := a.namespaces(ctx, store)
		if err != nil {
			return nil, err
		}
		for _, ns := range names {
			if err := a.snapshots(ctx, p, store, ns); err != nil {
				return nil, err
			}
		}
	}
	return p, nil
}

// namespaces lists the namespaces of a datastore. Servers older than PBS
// 2.2 have none: the root namespace is then the only one.
func (a *Adapter) namespaces(ctx context.Context, store string) ([]string, error) {
	var resp struct {
		Data []struct {
			NS string `json:"ns"`
		} `json:"data"`
	}
	if err := a.http.GetJSON(ctx, a.base+"/admin/datastore/"+url.PathEscape(store)+"/namespace", &resp); err != nil {
		var se *httpx.StatusError
		if errors.As(err, &se) && (se.Code == 404 || se.Code == 400) {
			return []string{""}, nil
		}
		if errors.As(err, &se) && se.Code == 403 {
			return nil, forbidden(store)
		}
		// The backups of the other namespaces must not vanish unnoticed.
		return nil, fmt.Errorf("datastore %s: namespaces: %w", store, err)
	}
	if len(resp.Data) == 0 {
		return []string{""}, nil
	}
	out := make([]string, 0, len(resp.Data))
	for _, n := range resp.Data {
		out = append(out, n.NS)
	}
	return out, nil
}

func forbidden(store string) error {
	return fmt.Errorf("datastore %s: HTTP 403, the token needs DatastoreAudit on /datastore/%s", store, store)
}

func (a *Adapter) snapshots(ctx context.Context, p *core.Partial, store, ns string) error {
	u := a.base + "/admin/datastore/" + url.PathEscape(store) + "/snapshots"
	if ns != "" {
		u += "?" + url.Values{"ns": {ns}}.Encode()
	}
	var resp struct {
		Data []snapshot `json:"data"`
	}
	if err := a.http.GetJSON(ctx, u, &resp); err != nil {
		var se *httpx.StatusError
		if errors.As(err, &se) && se.Code == 403 {
			return forbidden(store)
		}
		return fmt.Errorf("datastore %s: %w", store, err)
	}
	if err := httpx.Listed(resp.Data); err != nil {
		return fmt.Errorf("datastore %s: %w", store, err)
	}
	loc := store
	if ns != "" {
		loc += "/" + ns
	}
	for _, s := range resp.Data {
		if len(p.Backups) >= MaxSnapshots {
			return fmt.Errorf("more than %d snapshots", MaxSnapshots)
		}
		when := time.Unix(s.Time, 0).UTC()
		name := s.Type + "/" + s.ID + "/" + when.Format(time.RFC3339)
		b := core.Backup{
			Ref:       core.SourceRef{System: "pbs", Instance: a.o.Name, ID: loc + ":" + name},
			Name:      name,
			Location:  loc,
			CreatedAt: when,
			Status:    core.BackupOK,
			Protected: s.Protected,
		}
		if s.Size == nil {
			b.Status = core.BackupRunning
		} else {
			b.Size = *s.Size
		}
		if s.Verification != nil {
			b.Verified = s.Verification.State
		}
		for _, f := range s.Files {
			if f.CryptMode == "encrypt" {
				b.Encrypted = true
			}
		}
		if (s.Type == "vm" || s.Type == "ct") && isNumber(s.ID) {
			b.Hint = core.BackupHint{Kind: core.HintVMID, ID: s.ID, Instance: a.o.Link}
		}
		p.Backups = append(p.Backups, b)
	}
	return nil
}

func isNumber(s string) bool {
	_, err := strconv.Atoi(s)
	return err == nil
}
