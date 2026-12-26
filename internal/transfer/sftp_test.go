package transfer

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// sftpServer serves dir to the account "joueur.1a2b", password "essai". It
// says how many passwords it saw.
func sftpServer(t *testing.T, dir string) (address, fingerprint string, asked *int) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	asked = new(int)
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
		*asked++
		if c.User() != "joueur.1a2b" || string(password) != "essai" {
			return nil, errors.New("no")
		}
		return nil, nil
	}}
	cfg.AddHostKey(signer)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, chans, reqs, err := ssh.NewServerConn(conn, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					ch, in, err := nc.Accept()
					if err != nil {
						return
					}
					go func() {
						for r := range in {
							_ = r.Reply(r.Type == "subsystem", nil)
						}
					}()
					go func() {
						srv, err := sftp.NewServer(ch, sftp.ReadOnly(), sftp.WithServerWorkingDirectory(dir))
						if err == nil {
							_ = srv.Serve()
						}
						ch.Close()
					}()
				}
			}()
		}
	}()
	return "sftp://joueur.1a2b@" + l.Addr().String(), ssh.FingerprintSHA256(signer.PublicKey()), asked
}

func TestSFTP(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the server of this test serves a Unix folder")
	}
	dir := t.TempDir()
	want := map[string]string{"server.properties": "port=1", "vide": "", "world/region/r.0.0.mca": strings.Repeat("0123456789abcdef", 200_000), "world/é 🎮": "x"}
	for i := range 200 {
		want["plugins/p"+strconv.Itoa(i)+"/config.yml"] = strconv.Itoa(i)
	}
	for name, body := range want {
		at := filepath.Join(dir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(at), 0o755), os.WriteFile(at, []byte(body), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(os.Symlink("world", filepath.Join(dir, "lien")), os.Symlink("/etc", filepath.Join(dir, "dehors"))); err != nil {
		t.Fatal(err)
	}
	address, print, asked := sftpServer(t, dir)
	dial := (&net.Dialer{}).DialContext
	at := func(o Outside) *sftpSource {
		o.Address = address
		src, name, err := newSFTP(o, dial)
		if err != nil || name != "SFTP · 127.0.0.1" {
			t.Fatal(name, err)
		}
		return src.(*sftpSource)
	}

	// The key of the server first, then the password.
	var key *HostKeyError
	if _, err := at(Outside{Key: "essai"}).State(t.Context()); !errors.As(err, &key) || key.Shown != print || *asked != 0 {
		t.Fatalf("first time: %v, %d", err, *asked)
	}
	if _, err := at(Outside{Key: "essai", HostKey: "SHA256:other"}).State(t.Context()); !errors.As(err, &key) || key.Expected == "" || *asked != 0 {
		t.Errorf("another server: %v", err)
	}
	if _, err := at(Outside{Key: "wrong", HostKey: print}).State(t.Context()); err == nil || !strings.Contains(err.Error(), "mot de passe") || strings.Contains(err.Error(), "wrong") {
		t.Errorf("password: %v", err)
	}
	if _, err := at(Outside{Key: "essai", HostKey: print, Folder: "nowhere"}).State(t.Context()); err == nil {
		t.Error("no such folder")
	}

	src := at(Outside{Key: "essai", HostKey: print})
	id, err := src.Snapshot(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	got, err := Read(t.Context(), src, id, nil)
	if err != nil {
		t.Fatal(err)
	}
	links := 0
	for name, f := range got {
		body, ok := want[name]
		if !ok {
			links++
		} else if f.Size != int64(len(body)) {
			t.Errorf("%s: %d bytes", name, f.Size)
		}
	}
	if len(got) != len(want)+2 || links != 2 {
		t.Errorf("%d things, %d links", len(got), links)
	}
	one, err := Read(t.Context(), at(Outside{Key: "essai", HostKey: print, Folder: "/" + filepath.ToSlash(dir)[1:] + "/world/"}), id, nil)
	if err != nil || len(one) != 2 || one["region/r.0.0.mca"] != got["world/region/r.0.0.mca"] {
		t.Errorf("a folder: %v, %v", one, err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	body, err := src.OpenSnapshot(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	done := make(chan error, 1)
	go func() { _, err := io.Copy(io.Discard, body); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("goes on after the end")
		}
	case <-time.After(10 * time.Second):
		t.Error("stuck after the end")
	}
	body.Close()
}

func TestSFTPAddress(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"sftp://host", "sftp://a@", "sftp://a:secret@host", "https://a@host", "sftp://a@host/x", "sftp://a@host:x"} {
		if _, _, err := NewSFTP(Outside{Address: bad, Key: "k"}); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if _, _, err := NewSFTP(Outside{Address: "sftp://a@host"}); err == nil {
		t.Error("without a password")
	}
	src, _, err := NewSFTP(Outside{Address: "sftp://a@127.0.0.1:1", Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.State(t.Context()); err == nil || !strings.Contains(err.Error(), "SFTP") {
		t.Errorf("our own network: %v", err)
	}
}

// A file that grows is cut where the list said; one that shrinks is told.
func TestCapped(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	c := &capped{w: &buf, left: 5}
	if _, err := c.Write([]byte("abc")); err != nil || c.left != 2 {
		t.Error(err)
	}
	if n, err := c.Write([]byte("defg")); n != 2 || !errors.Is(err, errCapped) || buf.String() != "abcde" {
		t.Errorf("%d, %v, %s", n, err, buf.String())
	}
}
