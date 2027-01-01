package transfer

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// Outside says where a server that is not in the inventory is.
type Outside struct {
	Address string `json:"address"`            // of its page on a panel, of an archive, or sftp://
	Key     string `json:"key,omitempty"`      // client key of the panel, password, or what opens SSHKey
	SSHKey  string `json:"ssh_key,omitempty"`  // private key of the SFTP account
	Folder  string `json:"folder,omitempty"`   // of the archive, or by SFTP: only what it holds
	HostKey string `json:"host_key,omitempty"` // of the SFTP server: SHA256:…
	// Databases are those a person described: the panel, if any, gives its own.
	Databases []core.Database `json:"databases,omitempty"`
	// Postgres goes with a server of ours too.
	Postgres *PostgresCopy `json:"postgres,omitempty"`
	// Backup is a file that one of our own sources lists, instead of Address.
	Backup *core.SourceRef `json:"backup,omitempty"`
}

// PublicTransport only reaches the public Internet, and without a proxy:
// the address comes from a form, or from a panel nobody here runs.
func PublicTransport() http.RoundTripper {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy, tr.DialContext = nil, httpx.PublicDialer(30*time.Second).DialContext
	tr.ResponseHeaderTimeout = time.Minute
	return tr
}

// What was named cannot be used.
var (
	ErrArchive = errors.New("cette adresse ne donne pas une archive .zip ou .tar.gz")
	ErrBackup  = errors.New("cette sauvegarde n'est pas une archive .zip ou .tar.gz lisible : elle est peut-être chiffrée")
)

// keptArchive is a .zip or a .tar.gz kept somewhere. Nothing of it stays on this
// machine: it is read again each time.
type keptArchive struct {
	folder string
	// open gives the bytes from..to, or everything after from when to is 0.
	open func(ctx context.Context, from, to int64) (piece, error)
	// noPieces explains a .zip that cannot be read by pieces.
	noPieces string
	unusable error
}

type piece struct {
	io.ReadCloser
	size int64  // of the whole file, 0 when nobody says
	cut  bool   // these are the bytes asked, not the whole file
	mark string // changes with the file
}

func newArchive(folder string) *keptArchive {
	return &keptArchive{folder: strings.Trim(path.Clean("/"+strings.ReplaceAll(folder, `\`, "/")), "/"), unusable: ErrArchive,
		noPieces: "ce site ne permet pas de lire un .zip par morceaux : donne un .tar.gz, ou dépose l'archive ailleurs"}
}

// NewArchive reads the archive a web server gives at address. folder: only
// what it holds, as if it were the whole archive.
func NewArchive(address, folder string, tr http.RoundTripper) core.Source {
	a := newArchive(folder)
	a.open = webFile(address, &http.Client{Transport: tr, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 || req.URL.Scheme != "https" && via[0].URL.Scheme == "https" {
			return errors.New("redirection refusée")
		}
		return nil
	}})
	return a
}

// NewBackup reads an archive that one of our own sources keeps.
func NewBackup(from core.BackupReader, id, folder string) core.Source {
	a := newArchive(folder)
	a.unusable = ErrBackup
	a.open = func(ctx context.Context, from64, to int64) (piece, error) {
		p, err := from.OpenBackup(ctx, id, from64, to)
		return piece{ReadCloser: p.Body, size: p.Size, cut: true, mark: p.Mark}, err
	}
	return a
}

// webFile: the address may hold a token, it must not reach an error.
func webFile(address string, client *http.Client) func(ctx context.Context, from, to int64) (piece, error) {
	return func(ctx context.Context, from, to int64) (piece, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return piece{}, errors.New("adresse de l'archive invalide")
		}
		req.Header.Set("Accept-Encoding", "identity")
		if to > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, to-1))
		}
		resp, err := client.Do(req)
		if err != nil {
			var ue *url.Error
			if errors.As(err, &ue) {
				err = ue.Err
			}
			return piece{}, fmt.Errorf("archive, %s : %w", req.URL.Host, err)
		}
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
			resp.Body.Close()
			return piece{}, fmt.Errorf("l'adresse de l'archive répond « HTTP %d » : le lien a peut-être expiré", resp.StatusCode)
		}
		p := piece{ReadCloser: resp.Body, size: max(resp.ContentLength, 0)}
		if resp.StatusCode == http.StatusPartialContent {
			got, total, _ := strings.Cut(resp.Header.Get("Content-Range"), "/")
			p.cut = strings.HasPrefix(got, fmt.Sprintf("bytes %d-", from))
			p.size, _ = strconv.ParseInt(total, 10, 64)
		}
		p.mark = fmt.Sprintf("%d %s %s", p.size, resp.Header.Get("Etag"), resp.Header.Get("Last-Modified"))
		return p, nil
	}
}

type archiveInfo struct {
	zip  bool
	size int64
	mark string
}

func (a *keptArchive) info(ctx context.Context) (archiveInfo, error) {
	var i archiveInfo
	p, err := a.open(ctx, 0, 4)
	if err != nil {
		return i, err
	}
	defer p.Close()
	magic := make([]byte, 4)
	if _, err := io.ReadFull(p, magic); err != nil {
		return i, a.unusable
	}
	switch {
	case bytes.HasPrefix(magic, []byte("PK\x03\x04")):
		i.zip = true
	case !bytes.HasPrefix(magic, []byte{0x1f, 0x8b}):
		return i, a.unusable
	}
	if i.size, i.mark = p.size, p.mark; i.zip && (!p.cut || i.size <= 0) {
		return i, errors.New(a.noPieces)
	}
	return i, nil
}

func (a *keptArchive) State(ctx context.Context) (core.PlaceState, error) {
	i, err := a.info(ctx)
	return core.PlaceState{Power: "offline", DiskUsed: i.size, Snapshots: NeedSource}, err
}

// Snapshot makes nothing: the archive is already a copy.
func (a *keptArchive) Snapshot(ctx context.Context, _ string) (string, error) {
	i, err := a.info(ctx)
	return i.mark, err
}

func (a *keptArchive) HasSnapshot(ctx context.Context, id string) (bool, error) {
	i, err := a.info(ctx)
	return err == nil && i.mark == id, err
}

func (a *keptArchive) DeleteSnapshot(context.Context, string) error { return nil }

func (a *keptArchive) OpenSnapshot(ctx context.Context, id string) (io.ReadCloser, error) {
	i, err := a.info(ctx)
	if err != nil {
		return nil, err
	}
	if i.mark != id {
		return nil, errors.New("l'archive a changé depuis le début du transfert")
	}
	if !i.zip {
		p, err := a.open(ctx, 0, 0)
		if err != nil {
			return nil, err
		}
		if a.folder == "" {
			return p, nil
		}
		return a.rewrite(func(add adder) error {
			defer p.Close()
			return fromTar(p, add)
		}), nil
	}
	zr, err := zip.NewReader(&ranged{ctx: ctx, a: a, size: i.size}, i.size)
	if err != nil {
		return nil, fmt.Errorf("archive illisible : %w", err)
	}
	return a.rewrite(func(add adder) error { return fromZip(zr, add) }), nil
}

type adder func(h *tar.Header, r io.Reader) error

// rewrite gives as a tar.gz what fill adds, without a.folder.
func (a *keptArchive) rewrite(fill func(add adder) error) io.ReadCloser {
	pr, pw := io.Pipe()
	go func() {
		defer func() { // a library surprised by a file of someone else
			if v := recover(); v != nil {
				pw.CloseWithError(fmt.Errorf("archive illisible : %v", v))
			}
		}()
		gz, _ := gzip.NewWriterLevel(pw, gzip.NoCompression)
		tw := tar.NewWriter(gz)
		found := a.folder == ""
		err := fill(func(h *tar.Header, r io.Reader) error {
			name := strings.TrimLeft(h.Name, "/")
			if a.folder != "" {
				var ok bool
				if name, ok = strings.CutPrefix(path.Clean(name), a.folder+"/"); !ok {
					return nil
				}
				found = true
			}
			to := h.Linkname
			if h.Typeflag == tar.TypeLink { // a path of the archive, unlike a symbolic link
				var ok bool
				if to, ok = strings.CutPrefix(entryName(to), a.folder+"/"); !ok && a.folder != "" {
					return fmt.Errorf("%s est un lien vers %s, hors du dossier choisi", name, h.Linkname)
				}
			}
			out := tar.Header{Typeflag: h.Typeflag, Name: name, Linkname: to, Mode: h.Mode & 0o777, Size: h.Size, ModTime: h.ModTime, Format: tar.FormatPAX}
			if err := tw.WriteHeader(&out); err != nil {
				return err
			}
			if h.Size == 0 {
				return nil
			}
			_, err := io.Copy(tw, r)
			return err
		})
		if err == nil && !found {
			err = fmt.Errorf("le dossier %q n'est pas dans l'archive, ou il est vide", a.folder)
		}
		if err == nil {
			err = errors.Join(tw.Close(), gz.Close())
		}
		pw.CloseWithError(err) // nil: the end
	}()
	return pr
}

func fromTar(r io.Reader, add adder) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err == io.EOF {
			_, err = io.Copy(io.Discard, gz) // up to its checksum
			return err
		}
		if err != nil {
			return err
		}
		if err := add(h, tr); err != nil {
			return err
		}
	}
}

func fromZip(zr *zip.Reader, add adder) error {
	for _, f := range zr.File {
		if f.Flags&1 != 0 {
			return errors.New("cette archive est protégée par un mot de passe")
		}
		if f.UncompressedSize64 > 1<<62 {
			return zip.ErrFormat
		}
		// Old Windows tools write their own separator.
		h := &tar.Header{Typeflag: tar.TypeReg, Name: strings.ReplaceAll(f.Name, `\`, "/"), Mode: int64(f.Mode().Perm()), Size: int64(f.UncompressedSize64), ModTime: f.Modified}
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		kind := f.Mode().Type()
		if kind.IsDir() || strings.HasSuffix(h.Name, "/") {
			h.Typeflag, h.Size, h.Mode = tar.TypeDir, 0, 0o755
			if err := add(h, nil); err != nil {
				return err
			}
			continue
		}
		if kind != 0 && kind != fs.ModeSymlink {
			continue
		}
		if err := zipped(f, h, add); err != nil {
			return fmt.Errorf("%s : %w", h.Name, err)
		}
	}
	return nil
}

func zipped(f *zip.File, h *tar.Header, add adder) error {
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	if f.Mode().Type() == fs.ModeSymlink {
		to, err := io.ReadAll(io.LimitReader(r, 4096))
		if err != nil {
			return err
		}
		h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, string(to), 0
		return add(h, nil)
	}
	return add(h, r) // the reader checks the size and the checksum
}

// ranged reads the file at any place. A .zip is read almost
// in order: one open answer serves many reads.
type ranged struct {
	ctx  context.Context
	a    *keptArchive
	size int64
	at   int64 // where buf starts
	buf  []byte
}

const rangeSize = 8 << 20

func (r *ranged) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 { // a damaged .zip can point before its own start
		return 0, zip.ErrFormat
	}
	n := 0
	for n < len(p) {
		pos := off + int64(n)
		if pos >= r.size {
			return n, io.EOF
		}
		if pos < r.at || pos >= r.at+int64(len(r.buf)) {
			if err := r.fill(pos); err != nil {
				return n, err
			}
		}
		n += copy(p[n:], r.buf[pos-r.at:])
	}
	return n, nil
}

func (r *ranged) fill(pos int64) error {
	end := min(pos+rangeSize, r.size)
	p, err := r.a.open(r.ctx, pos, end)
	if err != nil {
		return err
	}
	defer p.Close()
	if !p.cut {
		return errors.New("le site n'a pas donné le morceau demandé")
	}
	buf := make([]byte, end-pos)
	if _, err := io.ReadFull(p, buf); err != nil {
		return err
	}
	r.at, r.buf = pos, buf
	return nil
}
