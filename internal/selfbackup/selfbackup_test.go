package selfbackup

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testPassword = "cheval pile agrafe correct"

// recipient is drawn once: the derivation is slow on purpose.
var recipient = func() Recipient {
	r, err := NewRecipient(testPassword)
	if err != nil {
		panic(err)
	}
	return r
}()

var day = time.Date(2026, 12, 24, 3, 30, 0, 0, time.UTC)

type fakeDB map[string][][]byte

func (f fakeDB) Collections() []string                      { return []string{"audit", "empty", "users"} }
func (f fakeDB) SchemaVersion(context.Context) (int, error) { return 1, nil }
func (f fakeDB) Dump(_ context.Context, c string, _ bool, fn func([]byte) error) error {
	for _, d := range f[c] {
		if err := fn(d); err != nil {
			return err
		}
	}
	return nil
}

// doc has the shape of a BSON document: its length first.
func doc(n int) []byte {
	b := make([]byte, n)
	binary.LittleEndian.PutUint32(b, uint32(n))
	return b
}

func sealed(t *testing.T, clear []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	w, _, err := seal(&out, recipient, day)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(clear); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestSealOpensOnlyWhole(t *testing.T) {
	for _, n := range []int{0, 1, chunkSize - 1, chunkSize, chunkSize + 1, 3 * chunkSize} {
		clear := bytes.Repeat([]byte{7}, n)
		raw := sealed(t, clear)
		r, err := unseal(bytes.NewReader(raw), testPassword, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := io.ReadAll(r); err != nil || !bytes.Equal(got, clear) {
			t.Fatalf("%d bytes: got %d, %v", n, len(got), err)
		}
	}
	raw := sealed(t, bytes.Repeat([]byte{7}, 3*chunkSize))
	head := bytes.IndexByte(raw[len(magic):], '\n') + len(magic) + 1
	enc := chunkSize + 16
	swapped := bytes.Clone(raw)
	copy(swapped[head:], raw[head+enc:head+2*enc])
	copy(swapped[head+enc:], raw[head:head+enc])
	flipped := bytes.Clone(raw)
	flipped[head+enc+5] ^= 1
	for name, bad := range map[string][]byte{"cut in a chunk": raw[:len(raw)-9], "cut between chunks": raw[:head+2*enc], "nothing left": raw[:head],
		"flipped": flipped, "swapped": swapped, "more": append(bytes.Clone(raw), 1)} {
		r, err := unseal(bytes.NewReader(bad), testPassword, nil)
		if err == nil {
			_, err = io.ReadAll(r)
		}
		if !errors.Is(err, ErrDamaged) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := unseal(bytes.NewReader(raw), "un autre mot de passe", nil); !errors.Is(err, ErrPassword) {
		t.Errorf("wrong password: %v", err)
	}
	if _, err := unseal(bytes.NewReader([]byte("PK\x03\x04 something else")), testPassword, nil); !errors.Is(err, ErrFormat) {
		t.Errorf("other file: %v", err)
	}
	if _, err := NewRecipient("trop court"); !errors.Is(err, ErrShortPassword) {
		t.Errorf("short: %v", err)
	}
}

func testContent(t *testing.T) Content {
	dir := t.TempDir()
	for name, body := range map[string]string{"packages/org.x/1.0.0/run": "program", "logs/org.x.log": "journal", "data-copies/org.x.json": "{}"} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	db := fakeDB{"users": {doc(5), doc(80)}}
	for range 9 {
		db["audit"] = append(db["audit"], doc(1<<20)) // several segments
	}
	return Content{DB: db, Files: []File{{Name: FileKey, Data: []byte("key")}, {Name: FileFinance, Path: filepath.Join(dir, "absent.json")}},
		ExtensionsDir: dir, Version: "test", Database: "cairn"}
}

func TestFolder(t *testing.T) {
	now := day
	f := &Folder{Dir: filepath.Join(t.TempDir(), "backups"), Now: func() time.Time { return now }}
	c := testContent(t)
	ctx := context.Background()
	b, sum, err := f.Create(ctx, recipient, c)
	if err != nil {
		t.Fatal(err)
	}
	if b.Name != "cairn-20261224-033000.cairnbak" || sum.Documents["audit"] != 9 || sum.Documents["users"] != 2 || sum.Extensions != 2 || len(sum.Files) != 1 {
		t.Fatalf("%+v %+v", b, sum)
	}
	path := filepath.Join(f.Dir, b.Name)
	raw, _ := os.ReadFile(path)
	if bytes.Contains(raw, []byte("manifest")) || bytes.Contains(raw, []byte("program")) {
		t.Error("clear text in the file")
	}
	if _, err := Verify(ctx, path, testPassword); err != nil {
		t.Error(err)
	}
	if err := os.WriteFile(path+".cut", raw[:len(raw)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(ctx, path+".cut", testPassword); !errors.Is(err, ErrDamaged) {
		t.Errorf("cut: %v", err)
	}
	out := filepath.Join(t.TempDir(), "out")
	if _, err := Extract(ctx, path+".cut", testPassword, out); !errors.Is(err, ErrDamaged) {
		t.Errorf("extract a cut one: %v", err)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a damaged backup was extracted")
	}
	if _, err := Extract(ctx, path, testPassword, out); err != nil {
		t.Error(err)
	}
	if k, _ := os.ReadFile(filepath.Join(out, FileKey)); string(k) != "key" {
		t.Errorf("key = %q", k)
	}

	// Old ones go, but neither other files nor the copies made before a restore.
	stranger := filepath.Join(f.Dir, "cairn-perso.cairnbak")
	_ = os.WriteFile(stranger, nil, 0o600)
	now = now.Add(time.Hour)
	if _, _, _, err := f.create(ctx, recipient, c, beforeTag); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		now = now.Add(24 * time.Hour)
		if _, _, err := f.Create(ctx, recipient, c); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := f.Prune(3); err != nil || n != 2 {
		t.Fatalf("pruned %d, %v", n, err)
	}
	list, _ := f.List()
	if len(list) != 4 || !list[3].Before || !list[0].At.Equal(now) {
		t.Errorf("left: %+v", list)
	}
	if _, err := os.Stat(stranger); err != nil {
		t.Error("deleted a file that is not a backup")
	}
	if _, _, err := f.Open("../" + b.Name); err == nil {
		t.Error("opened outside of the folder")
	}
}

type brokenDB struct{ fakeDB }

func (brokenDB) Dump(context.Context, string, bool, func([]byte) error) error {
	return errors.New("connection lost")
}

func TestFailureLeavesNothing(t *testing.T) {
	f := &Folder{Dir: t.TempDir(), Now: func() time.Time { return day }}
	c := testContent(t)
	s := &Service{Folder: f, Setting: func() *Setting { return &Setting{Recipient: recipient, Keep: 3} }, Content: func() (Content, error) { return c, nil }}
	if _, err := s.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	c.DB = brokenDB{}
	f.Now = func() time.Time { return day.Add(time.Hour) }
	if _, err := s.Run(context.Background()); err == nil {
		t.Fatal("no error")
	}
	if list, _ := os.ReadDir(f.Dir); len(list) != 1 {
		t.Errorf("folder: %v", list)
	}
	s.Setting = func() *Setting { return nil }
	if _, err := s.Run(context.Background()); !errors.Is(err, ErrNoPassword) {
		t.Errorf("no password: %v", err)
	}
}

// TestLeavesFilesToCairn: made by root, a backup belongs to who owns the
// folder.
func TestLeavesFilesToCairn(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	base := t.TempDir()
	if err := os.Chown(base, 1234, 1235); err != nil {
		t.Fatal(err)
	}
	f := &Folder{Dir: filepath.Join(base, "backups"), Now: func() time.Time { return day }}
	b, _, err := f.Create(context.Background(), recipient, testContent(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{f.Dir, filepath.Join(f.Dir, b.Name)} {
		if st, _ := os.Stat(p); !strings.Contains(fmt.Sprintf("%+v", st.Sys()), "Uid:1234 Gid:1235") {
			t.Errorf("%s: %+v", p, st.Sys())
		}
	}
}

// Names go by the second: two backups, or two restores, may share one.
func TestTwoInTheSameSecond(t *testing.T) {
	f := &Folder{Dir: t.TempDir()}
	for range 3 {
		if _, _, err := f.Create(context.Background(), recipient, testContent(t)); err != nil {
			t.Fatal(err)
		}
	}
	if list, err := f.List(); err != nil || len(list) != 3 {
		t.Errorf("kept %d backups, %v", len(list), err)
	}

	dir := t.TempDir()
	path, old := filepath.Join(dir, "key"), filepath.Join(dir, "key.avant-x")
	_ = os.WriteFile(path, []byte("1"), 0o600)
	for _, v := range []string{"2", "3", "4"} {
		_ = os.WriteFile(path+".new", []byte(v), 0o600)
		if err := swap(path, path+".new", old); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{path: "4", old: "1", old + "-2": "2", old + "-3": "3"} {
		if got, _ := os.ReadFile(name); string(got) != want {
			t.Errorf("%s = %q, want %q", filepath.Base(name), got, want)
		}
	}
}
