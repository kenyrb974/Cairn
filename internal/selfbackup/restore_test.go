package selfbackup

import (
	"context"
	"strings"
	"testing"
	"time"
)

// lateDB is a database a Cairn starts on once the plan was shown.
type lateDB struct {
	fakeDB
	asked  int
	marked bool
}

func (d *lateDB) KnownSchema() int                             { return 1 }
func (d *lateDB) Count(context.Context, string) (int64, error) { return 0, nil }
func (d *lateDB) Running(context.Context) (bool, time.Time, error) {
	d.asked++
	return d.asked > 1, day, nil
}
func (d *lateDB) SetRestoring(_ context.Context, on bool) error      { d.marked = on; return nil }
func (d *lateDB) Restoring(context.Context) (bool, error)            { return false, nil }
func (d *lateDB) Stage(context.Context, string, [][]byte) error      { return nil }
func (d *lateDB) StagedCount(context.Context, string) (int64, error) { return 1, nil }
func (d *lateDB) DropStaged(context.Context) error                   { return nil }
func (d *lateDB) Commit(context.Context, []string, int) error {
	panic("restored under a running Cairn")
}

func TestCairnStartedAfterThePlan(t *testing.T) {
	f := &Folder{Dir: t.TempDir(), Now: func() time.Time { return day }}
	b, _, err := f.Create(t.Context(), recipient, testContent(t))
	if err != nil {
		t.Fatal(err)
	}
	db, dir := &lateDB{}, t.TempDir()
	p, err := Prepare(t.Context(), f.Dir+"/"+b.Name, testPassword, Place{DB: db, Dir: dir, ExtensionsDir: dir + "/ext", Before: f, Now: f.Now})
	if err != nil || len(p.Problems) != 0 {
		t.Fatal(p, err)
	}
	if _, err := p.Apply(t.Context(), func(string) {}); err == nil || !strings.Contains(err.Error(), "rien n'a été remplacé") || db.marked {
		t.Errorf("%v, still marked %v", err, db.marked)
	}
}
