package proxmox

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// BackupAdapter lists vzdump backups on the storages of a Proxmox VE
// cluster (local, NFS, CIFS, PBS storages...). Read-only: GET only.
//
// The token needs Datastore.Audit and Datastore.AllocateSpace on the
// storages (role PVEDatastoreUser on /storage) and VM.Audit (PVEAuditor
// on /vms) to see every VM's backups.
type BackupAdapter struct {
	*Adapter
	storage, link string
	maxAge        time.Duration
}

// MaxBackups bounds one listing.
const MaxBackups = 50000

// NewBackups builds the backup adapter. storage limits the listing to one
// storage; link is the name of the proxmox source that owns the VMs.
func NewBackups(name, baseURL, token, caFile, storage, link string, maxAge time.Duration) (*BackupAdapter, error) {
	a, err := New(name, baseURL, token, caFile)
	if err != nil {
		return nil, err
	}
	return &BackupAdapter{Adapter: a, storage: storage, link: link, maxAge: maxAge}, nil
}

func (b *BackupAdapter) System() string        { return "proxmox-backups" }
func (b *BackupAdapter) Kind() core.Kind       { return core.KindBackup }
func (b *BackupAdapter) MaxAge() time.Duration { return b.maxAge }

type storageRes struct {
	Storage string          `json:"storage"`
	Node    string          `json:"node"`
	Content string          `json:"content"`
	Shared  json.RawMessage `json:"shared"`
	Status  string          `json:"status"`
}

type volume struct {
	VolID        string          `json:"volid"`
	CTime        int64           `json:"ctime"`
	Size         int64           `json:"size"`
	About        int64           `json:"approximate-size"` // instead of size, for some storages
	VMID         json.Number     `json:"vmid"`
	Notes        string          `json:"notes"`
	Subtype      string          `json:"subtype"`
	Format       string          `json:"format"`
	Protected    json.RawMessage `json:"protected"`
	Encrypted    string          `json:"encrypted"`
	Verification *struct {
		State string `json:"state"`
	} `json:"verification"`
}

func (b *BackupAdapter) Collect(ctx context.Context) (*core.Partial, error) {
	var resp struct {
		Data []storageRes `json:"data"`
	}
	if err := b.http.GetJSON(ctx, b.baseURL+"/api2/json/cluster/resources?type=storage", &resp); err != nil {
		return nil, fmt.Errorf("storages: %w", err)
	}
	if len(resp.Data) == 0 {
		// What a token without any right gets: its backups did not vanish.
		return nil, errors.New("no storage can be read: the token needs PVEDatastoreUser on /storage")
	}
	p := &core.Partial{}
	doneShared := map[string]bool{}
	found := false
	silent := map[string]string{} // storage that cannot be read -> as shown
	for _, s := range resp.Data {
		if b.storage != "" && s.Storage != b.storage {
			continue
		}
		if !hasContent(s.Content, "backup") {
			continue
		}
		shared := isTrue(s.Shared)
		if s.Status != "available" {
			if shared {
				silent[s.Storage] = s.Storage
			} else {
				silent[s.Node+"/"+s.Storage] = s.Storage + " (" + s.Node + ")"
			}
			continue
		}
		if shared && doneShared[s.Storage] {
			continue
		}
		found = true
		loc := s.Node + "/" + s.Storage
		if shared {
			doneShared[s.Storage] = true
			loc = s.Storage
		}
		var vols struct {
			Data []volume `json:"data"`
		}
		u := b.baseURL + "/api2/json/nodes/" + url.PathEscape(s.Node) + "/storage/" + url.PathEscape(s.Storage) + "/content?content=backup"
		if err := b.http.GetJSON(ctx, u, &vols); err != nil {
			return nil, fmt.Errorf("storage %s on %s: %w", s.Storage, s.Node, err)
		}
		for _, v := range vols.Data {
			if len(p.Backups) >= MaxBackups {
				return nil, fmt.Errorf("more than %d backups", MaxBackups)
			}
			v.Size = cmp.Or(v.Size, v.About)
			name := v.VolID[strings.Index(v.VolID, ":")+1:]
			bk := core.Backup{
				Ref:       core.SourceRef{System: "proxmox-backups", Instance: b.name, ID: loc + ":" + name},
				Name:      strings.TrimPrefix(name, "backup/"),
				Location:  loc,
				Size:      v.Size,
				CreatedAt: time.Unix(v.CTime, 0).UTC(),
				Status:    core.BackupOK,
				Protected: isTrue(v.Protected),
				Encrypted: v.Encrypted != "" && v.Encrypted != "0",
			}
			// Proxmox VE gives one byte to what its backup server has not
			// finished to receive.
			if strings.HasPrefix(v.Format, "pbs-") && v.Size <= 1 {
				bk.Status, bk.Size = core.BackupRunning, 0
			}
			if v.Verification != nil {
				bk.Verified = v.Verification.State
			}
			if id := v.VMID.String(); id != "" {
				bk.Hint = core.BackupHint{Kind: core.HintVMID, ID: id, Instance: b.link}
			} else {
				bk.Hint = core.GuessHint(name, b.link)
			}
			p.Backups = append(p.Backups, bk)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(silent)) {
		if !doneShared[key] { // another node reads it
			p.Warnings = append(p.Warnings, fmt.Sprintf("stockage %s injoignable : ses sauvegardes ne sont pas comptées", silent[key]))
		}
	}
	if !found && b.storage != "" {
		return nil, fmt.Errorf("storage %q not found, not available or without backup content", b.storage)
	}
	return p, nil
}

func hasContent(list, want string) bool {
	for _, c := range strings.Split(list, ",") {
		if strings.TrimSpace(c) == want {
			return true
		}
	}
	return false
}
