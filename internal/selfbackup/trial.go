package selfbackup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// A backup nobody ever restored is only a hope. A trial loads one next to
// the real data, prepares it like a real restore does, reads it, then
// erases it. The password is not needed right after a backup was made: the
// key of that very file is still in memory, and is forgotten after.

// Trial is where a backup is loaded to be tried.
type Trial interface {
	Load(ctx context.Context, collection string, docs [][]byte) error
	Count(ctx context.Context, collection string) (int64, error)
	// Prepare brings what was loaded to the version of this Cairn.
	Prepare(ctx context.Context, schema int) error
	// Check reads it like a Cairn that starts. files are those of the backup.
	Check(ctx context.Context, files map[string][]byte) error
	End(ctx context.Context) error
}

// Tested is the result of a trial.
type Tested struct {
	At        time.Time
	Backup    string
	Documents int64
	Took      time.Duration
	Err       error
}

var (
	ErrNoTrial = errors.New("la base de ce Cairn ne permet pas d'essayer une restauration")
	// ErrTooLong: the restore works, but not within the goal.
	ErrTooLong = errors.New("la restauration fonctionne, mais dépasse ton objectif")
)

// Test makes a backup, then restores it for a try.
func (s *Service) Test(ctx context.Context, progress func(done, total int)) (string, error) {
	if s.Trial == nil {
		return "", ErrNoTrial
	}
	var res Tested
	_, err := s.run(ctx, progress, func(b Info, key []byte) error {
		file, err := os.Open(filepath.Join(s.Folder.Dir, b.Name))
		if err != nil {
			return err
		}
		defer file.Close()
		if res, err = s.try(ctx, file, b.Name, "", key); err != nil {
			return err
		}
		return s.keep(ctx, res)
	})
	if err != nil {
		return "", err
	}
	return s.verdict(res)
}

// TestFile tries a backup of any age, with its password.
func (s *Service) TestFile(ctx context.Context, path, password string) (string, error) {
	if s.Trial == nil {
		return "", ErrNoTrial
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	res, err := s.try(ctx, file, filepath.Base(path), password, nil)
	if err != nil {
		return "", err
	}
	if err := s.keep(ctx, res); err != nil {
		return "", err
	}
	return s.verdict(res)
}

func (s *Service) keep(ctx context.Context, r Tested) error {
	if s.Tested == nil || ctx.Err() != nil { // stopped: neither good nor bad
		return ctx.Err()
	}
	return s.Tested(ctx, r)
}

func (s *Service) verdict(r Tested) (string, error) {
	if r.Err != nil {
		return "", fmt.Errorf("%s ne se restaure pas : %w", r.Backup, r.Err)
	}
	took := r.Took.Round(time.Second)
	done := fmt.Sprintf("%s restaurée à l'essai en %s, relue, puis effacée : %d documents", r.Backup, took, r.Documents)
	if set := s.Setting(); set != nil && set.RTO() > 0 && r.Took > set.RTO() {
		return done, fmt.Errorf("%w : %s au lieu de %s", ErrTooLong, took, set.RTO())
	}
	return done, nil
}

// try returns an error when nothing could be tried: it says nothing about
// the backup, and is not kept as a result.
func (s *Service) try(ctx context.Context, file *os.File, name, password string, key []byte) (res Tested, _ error) {
	start := time.Now()
	res = Tested{At: s.Folder.now().Truncate(time.Second), Backup: name}
	fail := func(err error) (Tested, error) { res.Err, res.Took = err, time.Since(start); return res, nil }
	clear, err := unseal(file, password, key)
	if errors.Is(err, ErrPassword) {
		return res, err
	}
	if err != nil {
		return fail(err)
	}
	t, err := s.Trial(ctx)
	if err != nil {
		return res, err
	}
	defer func() {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		if err := t.End(c); err != nil && res.Err == nil {
			res.Err = fmt.Errorf("données de l'essai non effacées : %w", err)
		}
	}()
	b := batches{load: func(coll string, docs [][]byte) error { return t.Load(ctx, coll, docs) }}
	files := map[string][]byte{}
	sum, err := read(ctx, clear, visitor{doc: b.add, file: func(name string, data []byte) error { files[name] = data; return nil }})
	if err == nil {
		err = b.flush()
	}
	if err != nil {
		return fail(err)
	}
	res.Documents = sum.Total()
	for c, want := range sum.Documents {
		got, err := t.Count(ctx, c)
		if err == nil && got != want {
			err = fmt.Errorf("%d documents écrits sur %d", got, want)
		}
		if err != nil {
			return fail(fmt.Errorf("%s : %w", c, err))
		}
	}
	if err := t.Prepare(ctx, sum.Manifest.Schema); err != nil {
		return fail(err)
	}
	if err := t.Check(ctx, files); err != nil {
		return fail(err)
	}
	res.Took = max(time.Since(start), time.Second) // shown in seconds: never 0
	return res, nil
}

// batches groups the documents of a backup by collection.
type batches struct {
	load func(collection string, docs [][]byte) error

	coll string
	docs [][]byte
	size int
}

func (b *batches) add(coll string, doc []byte) error {
	if coll != b.coll || b.size+len(doc) > segmentSize || len(b.docs) == 1000 {
		if err := b.flush(); err != nil {
			return err
		}
		b.coll = coll
	}
	b.docs, b.size = append(b.docs, doc), b.size+len(doc)
	return nil
}

func (b *batches) flush() error {
	if len(b.docs) == 0 {
		return nil
	}
	err := b.load(b.coll, b.docs)
	b.docs, b.size = nil, 0
	return err
}
