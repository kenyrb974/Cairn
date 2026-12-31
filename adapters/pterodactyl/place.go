package pterodactyl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// The files of a server, through the Client API: its backups to read them,
// an archive that is sent then unpacked to write them.

// ignoreNothing replaces the .pteroignore of the server: a copy must have
// every file. The panel takes an empty list for no list.
const ignoreNothing = "/.cairn-ignore-nothing"

// pieceName is where an archive waits to be unpacked.
const pieceName = ".cairn-transfer.tar.gz"

type place struct {
	a    *Adapter
	srv  core.Server
	slow *httpx.Client // no time limit but the context's
	raw  *http.Client  // to the nodes: the key of the panel stays here
	wait time.Duration
}

// Place needs the client key, like a restart.
func (a *Adapter) Place(_ context.Context, srv core.Server) (core.Place, error) {
	return a.place(srv)
}

func (a *Adapter) place(srv core.Server) (core.Place, error) {
	if _, err := a.clientURL(srv, ""); err != nil {
		return nil, err
	}
	hc := *a.power.HTTP
	hc.Timeout = 0
	slow := *a.power
	slow.HTTP = &hc
	return &place{a: a, srv: srv, slow: &slow, raw: &hc, wait: 3 * time.Second}, nil
}

func (p *place) url(path string) string {
	u, _ := p.a.clientURL(p.srv, path) // checked by Place
	return u
}

type placeInfo struct {
	Attributes struct {
		Suspended    bool    `json:"is_suspended"`
		Transferring bool    `json:"is_transferring"`
		Maintenance  bool    `json:"is_node_under_maintenance"`
		Status       *string `json:"status"`
		Limits       struct {
			Disk int64 `json:"disk"`
		} `json:"limits"`
		Features struct {
			Backups   int  `json:"backups"`
			Databases *int `json:"databases"` // null: no limit
		} `json:"feature_limits"`
	} `json:"attributes"`
}

func (i placeInfo) busy() bool {
	at := i.Attributes
	return at.Suspended || at.Transferring || at.Maintenance || at.Status != nil && *at.Status != ""
}

func (p *place) State(ctx context.Context) (core.PlaceState, error) {
	var st core.PlaceState
	var info placeInfo
	if err := p.a.power.GetJSON(ctx, p.url(""), &info); err != nil {
		return st, err
	}
	st.Busy, st.DiskTotal = info.busy(), info.Attributes.Limits.Disk<<20
	if st.Busy {
		return st, nil // the panel refuses the rest
	}
	var use stats
	if err := p.a.power.GetJSON(ctx, p.url("/resources"), &use); err != nil {
		return st, err
	}
	st.Power, st.DiskUsed = use.Attributes.State, use.Attributes.Resources.Disk
	list, err := p.backups(ctx)
	if err != nil {
		return st, err
	}
	st.Snapshots = info.Attributes.Features.Backups - len(slices.DeleteFunc(list, func(b backup) bool { return b.CompletedAt != nil && !b.IsSuccessful }))
	// Only a warning comes from it: a key without this right still copies.
	var dbs struct {
		Data []struct{} `json:"data"`
	}
	if p.a.power.GetJSON(ctx, p.url("/databases"), &dbs) == nil {
		st.Databases = len(dbs.Data)
		st.DatabaseRoom = -1
		if n := info.Attributes.Features.Databases; n != nil {
			st.DatabaseRoom = max(*n-st.Databases, 0)
		}
	}
	if p.a.http == nil {
		return st, nil // a panel of someone else: only read
	}
	// Only the Application API gives the limit of the node.
	var n struct {
		Attributes struct {
			UploadSize int64 `json:"upload_size"`
		} `json:"attributes"`
	}
	if err := p.a.http.GetJSON(ctx, p.a.baseURL+"/api/application/nodes/"+url.PathEscape(p.srv.NodeID), &n); err != nil {
		return st, err
	}
	st.MaxPiece = n.Attributes.UploadSize << 20
	return st, nil
}

func (p *place) backups(ctx context.Context) ([]backup, error) {
	b := *p.a
	b.http = p.a.power
	return fetchAll[backup](ctx, &b, "/api/client/servers/"+url.PathEscape(p.srv.UUID)+"/backups", nil)
}

// Snapshots are read now: the inventory may be an hour old.
func (p *place) Snapshots(ctx context.Context) ([]core.Snapshot, error) {
	list, err := p.backups(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]core.Snapshot, 0, len(list))
	for _, b := range list {
		out = append(out, core.Snapshot{ID: b.UUID, At: b.CreatedAt, Good: b.CompletedAt != nil && b.IsSuccessful, Locked: b.IsLocked})
	}
	return out, nil
}

type oneBackup struct {
	Attributes backup `json:"attributes"`
}

func (p *place) Snapshot(ctx context.Context, name string) (string, error) {
	var b oneBackup
	if err := p.slow.Post(ctx, p.url("/backups"), map[string]any{"name": name, "ignored": ignoreNothing}, &b); err != nil {
		return "", err
	}
	id := b.Attributes.UUID
	if id == "" {
		return "", errors.New("the panel gave no backup")
	}
	for b.Attributes.CompletedAt == nil {
		if err := p.pause(ctx); err != nil {
			return id, fmt.Errorf("%w: %w", core.ErrAccepted, err)
		}
		if err := p.follow(ctx, "/backups/"+url.PathEscape(id), &b); err != nil {
			return id, err
		}
	}
	if !b.Attributes.IsSuccessful {
		return "", fmt.Errorf("la sauvegarde a échoué sur le panel (%w)", core.ErrFailedThere)
	}
	return id, nil
}

func (p *place) pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(p.wait):
		return nil
	}
}

// follow reads how far the panel is. It may answer badly for a while without
// having stopped the work.
func (p *place) follow(ctx context.Context, path string, out any) error {
	for missed := 0; ; missed++ {
		err := p.a.power.GetJSON(ctx, p.url(path), out)
		if err == nil {
			return nil
		}
		if missed == 4 {
			return fmt.Errorf("%w: %w", core.ErrAccepted, err)
		}
		if perr := p.pause(ctx); perr != nil {
			return fmt.Errorf("%w: %w", core.ErrAccepted, perr)
		}
	}
}

func (p *place) HasSnapshot(ctx context.Context, id string) (bool, error) {
	var b oneBackup
	err := p.a.power.GetJSON(ctx, p.url("/backups/"+url.PathEscape(id)), &b)
	var se *httpx.StatusError
	if errors.As(err, &se) && se.Code == http.StatusNotFound {
		return false, nil
	}
	return err == nil && b.Attributes.CompletedAt != nil && b.Attributes.IsSuccessful, err
}

// SetSnapshotLock: the panel only knows how to change to the other state, so
// what it is now is read first, and what it became after.
func (p *place) SetSnapshotLock(ctx context.Context, id string, locked bool) error {
	at := "/backups/" + url.PathEscape(id)
	var b oneBackup
	if err := p.a.power.GetJSON(ctx, p.url(at), &b); err != nil {
		return &core.Refusal{Reason: err.Error()} // nothing was sent
	}
	if b.Attributes.IsLocked == locked {
		return nil
	}
	if err := p.a.power.Post(ctx, p.url(at+"/lock"), map[string]any{}, &b); err != nil {
		return err
	}
	if b.Attributes.IsLocked != locked {
		return fmt.Errorf("quelqu'un d'autre a changé cette protection au même moment (%w)", core.ErrFailedThere)
	}
	return nil
}

type signed struct {
	Attributes struct {
		URL string `json:"url"`
	} `json:"attributes"`
}

// send talks to a node, or to the store of the backups. The address holds
// a token: it must not reach an error.
func (p *place) send(req *http.Request, what string) (*http.Response, error) {
	resp, err := p.raw.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("%s, %s: %w", what, req.URL.Host, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		resp.Body.Close()
		return nil, &httpx.StatusError{Code: resp.StatusCode, URL: what + ", " + req.URL.Host, Body: string(body)}
	}
	return resp, nil
}

var errBackupURL = errors.New("the panel gave an invalid address for the backup")

// SnapshotURL: signed by the panel, for this backup only, 15 minutes at most.
func (p *place) SnapshotURL(ctx context.Context, id string) (string, error) {
	var to signed
	if err := p.a.power.GetJSON(ctx, p.url("/backups/"+url.PathEscape(id)+"/download"), &to); err != nil {
		return "", err
	}
	u, err := url.Parse(to.Attributes.URL)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.User != nil {
		return "", errBackupURL
	}
	return u.String(), nil
}

// OpenSnapshot goes on by itself after a cut: see download.
func (p *place) OpenSnapshot(ctx context.Context, id string) (io.ReadCloser, error) {
	d := &download{p: p, ctx: ctx, id: id, size: -1}
	if err := d.open(); err != nil {
		return nil, err
	}
	return d, nil
}

func (p *place) DeleteSnapshot(ctx context.Context, id string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, p.url("/backups/"+url.PathEscape(id)), nil)
	if err != nil {
		return err
	}
	for k, v := range p.a.power.Headers {
		req.Header.Set(k, v)
	}
	resp, err := p.send(req, "deletion of a backup")
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func (p *place) RestoreSnapshot(ctx context.Context, id string) error {
	if err := p.slow.Post(ctx, p.url("/backups/"+url.PathEscape(id)+"/restore"), map[string]any{"truncate": true}, nil); err != nil {
		return p.whyNoRestore(ctx, id, err)
	}
	for {
		if err := p.pause(ctx); err != nil {
			return fmt.Errorf("%w: %w", core.ErrAccepted, err)
		}
		var info placeInfo
		if err := p.follow(ctx, "", &info); err != nil {
			return err
		}
		if s := info.Attributes.Status; s == nil || *s != "restoring_backup" {
			return p.restored(ctx)
		}
	}
}

// whyNoRestore: the Wings of Pelican downloads no backup from a private
// address its configuration does not allow, and the panel only says "500".
func (p *place) whyNoRestore(ctx context.Context, id string, err error) error {
	var se *httpx.StatusError
	if p.a.system != "pelican" || !errors.As(err, &se) || se.Code != http.StatusInternalServerError {
		return err
	}
	link, lerr := p.SnapshotURL(ctx, id)
	if lerr != nil {
		return err
	}
	u, lerr := url.Parse(link)
	if lerr != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ips, _ := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	if !slices.ContainsFunc(ips, func(ip netip.Addr) bool { ip = ip.Unmap(); return ip.IsPrivate() || ip.IsLoopback() }) {
		return err
	}
	return fmt.Errorf("si les sauvegardes sont sur un stockage S3 à une adresse privée, Pelican refuse de les restaurer : ajoute %s à system.backups.restore_host_allowlist dans la configuration de Wings, relance Wings, puis recommence (%w)", u.Hostname(), err)
}

// restored reads in the activity of the server how the last restore ended:
// its state is the same after a failure.
func (p *place) restored(ctx context.Context) error {
	var out struct {
		Data []struct {
			Attributes struct {
				Event string    `json:"event"`
				At    time.Time `json:"timestamp"`
			} `json:"attributes"`
		} `json:"data"`
	}
	q := url.Values{"filter[event]": {"backup.restore"}, "sort": {"-timestamp"}, "per_page": {"20"}}
	if err := p.a.power.GetJSON(ctx, p.url("/activity?"+q.Encode()), &out); err != nil {
		return fmt.Errorf("%w: %w", core.ErrUnconfirmed, err)
	}
	// Two events of the same second come in any order.
	var began time.Time
	for _, e := range out.Data {
		if e.Attributes.Event == "server:backup.restore" && e.Attributes.At.After(began) {
			began = e.Attributes.At
		}
	}
	end := core.ErrUnconfirmed
	for _, e := range out.Data {
		if began.IsZero() || e.Attributes.At.Before(began) {
			continue
		}
		switch {
		case strings.HasSuffix(e.Attributes.Event, "backup.restore-failed"):
			return fmt.Errorf("la restauration a échoué sur le panel, des fichiers peuvent manquer (%w)", core.ErrFailedThere)
		case strings.HasSuffix(e.Attributes.Event, "backup.restore-complete"):
			end = nil
		}
	}
	return end
}

func (p *place) RemoveFolder(ctx context.Context, name string) error {
	return p.RemovePaths(ctx, []string{name})
}

func (p *place) RemovePaths(ctx context.Context, paths []string) error {
	list := make([]string, len(paths))
	for i, name := range paths {
		if list[i] = strings.Trim(path.Clean("/"+name), "/"); list[i] == "" {
			return errors.New("refusing to empty the server")
		}
	}
	if len(list) == 0 {
		return nil
	}
	return p.slow.Post(ctx, p.url("/files/delete"), map[string]any{"root": "/", "files": list}, nil)
}

func (p *place) TopNames(ctx context.Context) ([]string, error) {
	var out struct {
		Data []struct {
			Attributes struct {
				Name string `json:"name"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := p.a.power.GetJSON(ctx, p.url("/files/list?directory=%2F"), &out); err != nil {
		return nil, err
	}
	names := make([]string, len(out.Data))
	for i, x := range out.Data {
		names[i] = x.Attributes.Name
	}
	return names, nil
}

func (p *place) Unpack(ctx context.Context, size int64, r io.Reader) error {
	defer func() {
		// Also after a failure: it takes room.
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_ = p.a.power.Post(c, p.url("/files/delete"), map[string]any{"root": "/", "files": []string{pieceName}}, nil)
	}()
	var to signed
	if err := p.a.power.GetJSON(ctx, p.url("/files/upload"), &to); err != nil {
		return err
	}
	u, err := url.Parse(to.Attributes.URL)
	if err != nil {
		return errors.New("the panel gave an invalid address to send files")
	}
	q := u.Query()
	q.Set("directory", "/")
	u.RawQuery = q.Encode()

	// The form is written by hand around the file, to know its length.
	var head strings.Builder
	mw := multipart.NewWriter(&head)
	if _, err := mw.CreateFormFile("files", pieceName); err != nil {
		return err
	}
	tail := "\r\n--" + mw.Boundary() + "--\r\n"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), io.MultiReader(strings.NewReader(head.String()), r, strings.NewReader(tail)))
	if err != nil {
		return err
	}
	req.ContentLength = int64(head.Len()) + size + int64(len(tail))
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := p.send(req, "upload of "+strconv.FormatInt(size>>20, 10)+" MiB")
	if err != nil {
		return err
	}
	resp.Body.Close()
	return p.slow.Post(ctx, p.url("/files/decompress"), map[string]any{"root": "/", "file": pieceName}, nil)
}
