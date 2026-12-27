package transfer

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// The files of a server, read by SFTP. Nothing is written there: no snapshot
// can be made, so the files are read as they are, and the server must be
// stopped by its owner.

const (
	sftpTimeout = 30 * time.Second
	sftpSmall   = 256 << 10 // read whole, several at once: each costs a round trip
	sftpAhead   = 32
	sftpDepth   = 100
	sftpID      = "sftp" // what stands for a snapshot
)

// SFTPLabel comes before the name of a server, for people.
const SFTPLabel = "SFTP · "

// MaxSSHKey is far more than a private key takes.
const MaxSSHKey = 20_000

// HostKeyError says which key a server showed: a person compares it with the
// one their provider gives.
type HostKeyError struct {
	Shown    string
	Expected string // "" the first time
}

func (e *HostKeyError) Error() string {
	if e.Expected == "" {
		return "empreinte du serveur SFTP à vérifier : " + e.Shown
	}
	return "le serveur SFTP montre une autre empreinte, " + e.Shown + " : ce n'est peut-être pas le bon serveur"
}

type sftpSource struct {
	addr, user, hostKey, folder string
	auth                        []ssh.AuthMethod
	dial                        func(ctx context.Context, network, addr string) (net.Conn, error)
}

// ReadAsIs tells a source that makes no snapshot.
func ReadAsIs(s core.Source) bool {
	switch s.(type) {
	case *sftpSource, *keptArchive:
		return true
	}
	return false
}

// IsSFTP tells an address NewSFTP takes: sftp://user@host:port.
func IsSFTP(address string) bool {
	return len(address) > 7 && strings.EqualFold(address[:7], "sftp://")
}

// NewSFTP reads o.Folder, or the folder the account opens on. It only reaches
// the public Internet.
func NewSFTP(o Outside) (core.Source, string, error) {
	return newSFTP(o, httpx.PublicDialer(sftpTimeout).DialContext)
}

func newSFTP(o Outside, dial func(ctx context.Context, network, addr string) (net.Conn, error)) (core.Source, string, error) {
	u, err := url.Parse(o.Address)
	if err == nil {
		if _, ok := u.User.Password(); ok {
			return nil, "", errors.New("Écris le mot de passe SFTP dans son champ, pas dans l'adresse.")
		}
	}
	if err != nil || SFTPHost(o.Address) == "" {
		return nil, "", errors.New("Donne l'adresse SFTP sous la forme sftp://compte@serveur:port.") // the error would show it
	}
	auth, err := sftpAuth(o)
	if err != nil {
		return nil, "", err
	}
	port := u.Port()
	if port == "" {
		port = "22"
	}
	folder := "."
	if f := strings.TrimSpace(o.Folder); f != "" {
		folder = path.Clean(strings.ReplaceAll(f, `\`, "/"))
	}
	return &sftpSource{addr: net.JoinHostPort(u.Hostname(), port), user: u.User.Username(), auth: auth, hostKey: o.HostKey, folder: folder, dial: dial}, SFTPLabel + u.Hostname(), nil
}

// Errors of a private key: true wherever it was typed.
var (
	ErrKeyFormat = errors.New("cette clé SSH n'est pas lisible : il faut la clé privée entière, au format OpenSSH ou PEM")
	ErrKeyPuTTY  = errors.New("cette clé SSH est au format PuTTY : exporte-la au format OpenSSH, dans le menu Conversions de PuTTYgen")
	ErrKeyLocked = errors.New("cette clé SSH est protégée : il faut sa phrase secrète, et c'est peut-être une autre")
)

// CheckSSHKey says what is wrong with a private key. It connects to nothing.
func CheckSSHKey(key, passphrase string) error {
	_, _, err := parseSSHKey(key, passphrase)
	return err
}

// parseSSHKey also tells whether the passphrase served to open the key.
func parseSSHKey(key, passphrase string) (signer ssh.Signer, locked bool, err error) {
	raw := []byte(strings.TrimSpace(strings.ReplaceAll(key, "\r\n", "\n")) + "\n")
	if bytes.HasPrefix(raw, []byte("PuTTY-User-Key-File")) {
		return nil, false, ErrKeyPuTTY
	}
	signer, err = ssh.ParsePrivateKey(raw)
	var missing *ssh.PassphraseMissingError
	switch {
	case err == nil:
		return signer, false, nil
	case !errors.As(err, &missing):
		return nil, false, ErrKeyFormat
	}
	if signer, err = ssh.ParsePrivateKeyWithPassphrase(raw, []byte(passphrase)); err != nil {
		return nil, true, ErrKeyLocked
	}
	return signer, true, nil
}

// sftpAuth gives the ways in. A server may ask for the key, then for a
// password: o.Key is one when the key opens without it.
func sftpAuth(o Outside) ([]ssh.AuthMethod, error) {
	var out []ssh.AuthMethod
	password := o.Key
	if o.SSHKey != "" {
		signer, locked, err := parseSSHKey(o.SSHKey, o.Key)
		if err != nil {
			return nil, err
		}
		if locked {
			password = ""
		}
		out = append(out, ssh.PublicKeys(signer))
	}
	if password != "" {
		out = append(out, ssh.Password(password), ssh.KeyboardInteractive(func(_, _ string, questions []string, echos []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range questions {
				if !echos[i] {
					answers[i] = password
				}
			}
			return answers, nil
		}))
	}
	if len(out) == 0 {
		return nil, errors.New("Il faut le mot de passe du compte SFTP, ou sa clé SSH.")
	}
	return out, nil
}

// SFTPHost is the server an sftp:// address leads to, "" when it is not a
// full one: an account, a server, and neither a password nor a folder.
func SFTPHost(address string) string {
	u, err := url.Parse(address)
	if err != nil || !strings.EqualFold(u.Scheme, "sftp") || u.Hostname() == "" || u.User.Username() == "" || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" {
		return ""
	}
	if _, ok := u.User.Password(); ok {
		return ""
	}
	return u.Host
}

// open connects, and gives what ends the connection.
func (s *sftpSource) open(ctx context.Context) (*sftp.Client, func(), error) {
	conn, err := s.dial(ctx, "tcp", s.addr)
	if err != nil {
		return nil, nil, fmt.Errorf("serveur SFTP injoignable : %w", err)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	end := func() { stop(); conn.Close() }
	var key error
	cfg := &ssh.ClientConfig{User: s.user, Timeout: sftpTimeout, HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
		if got := ssh.FingerprintSHA256(k); got != s.hostKey {
			key = &HostKeyError{Shown: got, Expected: s.hostKey}
			return key // before the password is sent, or the key used
		}
		return nil
	}, Auth: s.auth}
	_ = conn.SetDeadline(time.Now().Add(sftpTimeout))
	c, chans, reqs, err := ssh.NewClientConn(conn, s.addr, cfg)
	if err != nil {
		end()
		switch {
		case ctx.Err() != nil:
			return nil, nil, ctx.Err()
		case key != nil:
			return nil, nil, key
		case strings.Contains(err.Error(), "unable to authenticate"):
			return nil, nil, errors.New("le serveur SFTP refuse le compte, le mot de passe ou la clé")
		}
		return nil, nil, fmt.Errorf("connexion SFTP refusée : %w", err)
	}
	_ = conn.SetDeadline(time.Time{})
	cl := ssh.NewClient(c, chans, reqs)
	sc, err := sftp.NewClient(cl, sftp.UseConcurrentReads(true))
	if err != nil {
		end()
		return nil, nil, fmt.Errorf("ce serveur n'offre pas le SFTP : %w", err)
	}
	return sc, func() { sc.Close(); cl.Close(); end() }, nil
}

// State only checks that the folder can be read: how much it holds is known
// once it was.
func (s *sftpSource) State(ctx context.Context) (core.PlaceState, error) {
	c, end, err := s.open(ctx)
	if err != nil {
		return core.PlaceState{}, err
	}
	defer end()
	list, err := c.ReadDirContext(ctx, s.folder)
	if err != nil {
		return core.PlaceState{}, fmt.Errorf("dossier %q illisible par SFTP : %w", s.folder, err)
	}
	if len(list) == 0 {
		return core.PlaceState{}, fmt.Errorf("dossier %q vide", s.folder)
	}
	return core.PlaceState{Power: "offline", Snapshots: NeedSource}, nil
}

func (s *sftpSource) Snapshot(ctx context.Context, _ string) (string, error) {
	_, err := s.State(ctx)
	return sftpID, err
}

func (s *sftpSource) HasSnapshot(_ context.Context, id string) (bool, error) {
	return id == sftpID, nil
}

func (s *sftpSource) DeleteSnapshot(context.Context, string) error { return nil }

func (s *sftpSource) OpenSnapshot(ctx context.Context, _ string) (io.ReadCloser, error) {
	ctx, cancel := context.WithCancel(ctx)
	c, end, err := s.open(ctx)
	if err != nil {
		cancel()
		return nil, err
	}
	body := (&keptArchive{}).rewrite(func(add adder) error {
		defer end()
		defer cancel()
		return readSFTP(ctx, c, s.folder, add)
	})
	return struct {
		io.Reader
		io.Closer
	}{body, closer(func() error { cancel(); return body.Close() })}, nil
}

type closer func() error

func (f closer) Close() error { return f() }

// sftpEntry is one thing to add. ready gives the content of a small file, and
// is nil for the rest.
type sftpEntry struct {
	h     *tar.Header
	at    string
	ready chan sftpContent
}

type sftpContent struct {
	body []byte
	err  error
}

func readSFTP(ctx context.Context, c *sftp.Client, root string, add adder) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	entries := make(chan sftpEntry, sftpAhead)
	var walked error
	go func() {
		defer close(entries)
		slots := make(chan struct{}, sftpAhead)
		walked = walkSFTP(ctx, c, root, "", 0, func(e sftpEntry) error {
			if e.h.Typeflag == tar.TypeReg && e.h.Size <= sftpSmall {
				e.ready = make(chan sftpContent, 1)
				select {
				case slots <- struct{}{}:
				case <-ctx.Done():
					return ctx.Err()
				}
				go func() {
					defer func() { <-slots }()
					var buf bytes.Buffer
					err := copySFTP(c, e, &buf)
					e.ready <- sftpContent{buf.Bytes(), err}
				}()
			}
			select {
			case entries <- e:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	for e := range entries {
		var err error
		switch {
		case e.ready != nil:
			var got sftpContent
			select {
			case got = <-e.ready:
			case <-ctx.Done():
				return ctx.Err()
			}
			if err = got.err; err == nil {
				err = add(e.h, bytes.NewReader(got.body))
			}
		case e.h.Typeflag == tar.TypeReg:
			pr, pw := io.Pipe()
			go func() { pw.CloseWithError(copySFTP(c, e, pw)) }()
			err = add(e.h, pr)
			pr.Close()
		default:
			err = add(e.h, nil)
		}
		if err != nil {
			return fmt.Errorf("%s : %w", e.h.Name, err)
		}
	}
	return walked
}

// copySFTP gives as many bytes as the list of the folder said: a log may grow
// meanwhile.
func copySFTP(c *sftp.Client, e sftpEntry, w io.Writer) error {
	f, err := c.Open(e.at)
	if err != nil {
		return err
	}
	defer f.Close()
	left := &capped{w: w, left: e.h.Size}
	if _, err := f.WriteTo(left); err != nil && !errors.Is(err, errCapped) {
		return err
	}
	if left.left > 0 {
		return errors.New("ce fichier a changé pendant la lecture : arrête le serveur de départ, puis reprends")
	}
	return nil
}

var errCapped = errors.New("enough")

type capped struct {
	w    io.Writer
	left int64
}

func (c *capped) Write(p []byte) (int, error) {
	n, err := c.w.Write(p[:min(int64(len(p)), c.left)])
	c.left -= int64(n)
	if err == nil && n < len(p) {
		err = errCapped
	}
	return n, err
}

func walkSFTP(ctx context.Context, c *sftp.Client, at, name string, depth int, each func(e sftpEntry) error) error {
	if depth > sftpDepth {
		return fmt.Errorf("%s : trop de dossiers les uns dans les autres", name)
	}
	list, err := c.ReadDirContext(ctx, at)
	if err != nil {
		return fmt.Errorf("%s : %w", name+"/", err)
	}
	slices.SortFunc(list, func(a, b os.FileInfo) int { return strings.Compare(a.Name(), b.Name()) })
	for _, i := range list {
		n := i.Name()
		if n == "." || n == ".." || n == "" || strings.ContainsAny(n, "/\x00") {
			continue // never an honest server
		}
		e := sftpEntry{at: path.Join(at, n), h: &tar.Header{Name: path.Join(name, n), Mode: int64(i.Mode().Perm()), ModTime: i.ModTime(), Typeflag: tar.TypeReg}}
		switch i.Mode().Type() {
		case 0:
			e.h.Size = max(i.Size(), 0)
		case fs.ModeDir:
			e.h.Typeflag = tar.TypeDir
		case fs.ModeSymlink:
			e.h.Typeflag = tar.TypeSymlink
			if e.h.Linkname, err = c.ReadLink(e.at); err != nil {
				return fmt.Errorf("%s : %w", e.h.Name, err)
			}
		default:
			continue
		}
		if err := each(e); err != nil {
			return err
		}
		if e.h.Typeflag == tar.TypeDir {
			if err := walkSFTP(ctx, c, e.at, e.h.Name, depth+1, each); err != nil {
				return err
			}
		}
	}
	return nil
}
