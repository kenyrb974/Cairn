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
	Key     string `json:"key,omitempty"`      // client key of the panel, or password
	Folder  string `json:"folder,omitempty"`   // of the archive, or by SFTP: only what it holds
	HostKey string `json:"host_key,omitempty"` // of the SFTP server: SHA256:…
}

// PublicTransport only reaches the public Internet, and without a proxy:
// the address comes from a form, or from a panel nobody here runs.
func PublicTransport() http.RoundTripper {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy, tr.DialContext = nil, httpx.PublicDialer(30*time.Second).DialContext
	tr.ResponseHeaderTimeout = time.Minute
	return tr
}

// ErrArchive: what the address gives cannot be used.
var ErrArchive = errors.New("cette adresse ne donne pas une archive .zip ou .tar.gz")

// webArchive is a .zip or a .tar.gz that a web server gives. Nothing is kept
// on this machine: it is read again each time.
type webArchive struct {
	address string
	folder  string
	http    *http.Client
}

// NewArchive reads the archive at address. folder: only what it holds, as
// if it were the whole archive.
func NewArchive(address, folder string, tr http.RoundTripper) core.Source {
	return &webArchive{address: address, folder: strings.Trim(path.Clean("/"+strings.ReplaceAll(folder, `\`, "/")), "/"), http: &http.Client{Transport: tr, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 || req.URL.Scheme != "https" && via[0].URL.Scheme == "https" {
			return errors.New("redirection refusée")
		}
		return nil
	}}}
}

// get asks for the bytes from..to, or for everything when to is 0. The
// address may hold a token: it must not reach an error.
func (a *webArchive) get(ctx context.Context, from, to int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.address, nil)
	if err != nil {
		return nil, errors.New("adresse de l'archive invalide")
	}
	req.Header.Set("Accept-Encoding", "identity")
	if to > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, to-1))
	}
	resp, err := a.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("archive, %s : %w", req.URL.Host, err)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		resp.Body.Close()
		return nil, fmt.Errorf("l'adresse de l'archive répond « HTTP %d » : le lien a peut-être expiré", resp.StatusCode)
	}
	return resp, nil
}

type archiveInfo struct {
	zip    bool
	size   int64 // 0 when the server does not say
	ranges bool
	mark   string // changes with the file
}

func (a *webArchive) info(ctx context.Context) (archiveInfo, error) {
	var i archiveInfo
	resp, err := a.get(ctx, 0, 4)
	if err != nil {
		return i, err
	}
	defer resp.Body.Close()
	magic := make([]byte, 4)
	if _, err := io.ReadFull(resp.Body, magic); err != nil {
		return i, ErrArchive
	}
	switch {
	case bytes.HasPrefix(magic, []byte("PK\x03\x04")):
		i.zip = true
	case !bytes.HasPrefix(magic, []byte{0x1f, 0x8b}):
		return i, ErrArchive
	}
	if i.ranges = resp.StatusCode == http.StatusPartialContent; i.ranges {
		_, total, _ := strings.Cut(resp.Header.Get("Content-Range"), "/")
		i.size, _ = strconv.ParseInt(total, 10, 64)
	} else {
		i.size = max(resp.ContentLength, 0)
	}
	if i.zip && (!i.ranges || i.size <= 0) {
		return i, errors.New("ce site ne permet pas de lire un .zip par morceaux : donne un .tar.gz, ou dépose l'archive ailleurs")
	}
	i.mark = fmt.Sprintf("%d %s %s", i.size, resp.Header.Get("Etag"), resp.Header.Get("Last-Modified"))
	return i, nil
}

func (a *webArchive) State(ctx context.Context) (core.PlaceState, error) {
	i, err := a.info(ctx)
	return core.PlaceState{Power: "offline", DiskUsed: i.size, Snapshots: NeedSource}, err
}

// Snapshot makes nothing: the archive is already a copy.
func (a *webArchive) Snapshot(ctx context.Context, _ string) (string, error) {
	i, err := a.info(ctx)
	return i.mark, err
}

func (a *webArchive) HasSnapshot(ctx context.Context, id string) (bool, error) {
	i, err := a.info(ctx)
	return err == nil && i.mark == id, err
}

func (a *webArchive) DeleteSnapshot(context.Context, string) error { return nil }

func (a *webArchive) OpenSnapshot(ctx context.Context, id string) (io.ReadCloser, error) {
	i, err := a.info(ctx)
	if err != nil {
		return nil, err
	}
	if i.mark != id {
		return nil, errors.New("l'archive a changé depuis le début du transfert")
	}
	if !i.zip {
		resp, err := a.get(ctx, 0, 0)
		if err != nil || a.folder == "" {
			if err != nil {
				return nil, err
			}
			return resp.Body, nil
		}
		return a.rewrite(func(add adder) error {
			defer resp.Body.Close()
			return fromTar(resp.Body, add)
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
func (a *webArchive) rewrite(fill func(add adder) error) io.ReadCloser {
	pr, pw := io.Pipe()
	go func() {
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
			out := tar.Header{Typeflag: h.Typeflag, Name: name, Linkname: h.Linkname, Mode: h.Mode & 0o777, Size: h.Size, ModTime: h.ModTime, Format: tar.FormatPAX}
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

// ranged reads a file of a web server at any place. A .zip is read almost
// in order: one open answer serves many reads.
type ranged struct {
	ctx  context.Context
	a    *webArchive
	size int64
	at   int64 // where buf starts
	buf  []byte
}

const rangeSize = 8 << 20

func (r *ranged) ReadAt(p []byte, off int64) (int, error) {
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
	resp, err := r.a.get(r.ctx, pos, end)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || !strings.HasPrefix(resp.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", pos)) {
		return errors.New("le site n'a pas donné le morceau demandé")
	}
	buf := make([]byte, end-pos)
	if _, err := io.ReadFull(resp.Body, buf); err != nil {
		return err
	}
	r.at, r.buf = pos, buf
	return nil
}
