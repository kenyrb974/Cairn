package selfbackup

import (
	"context"
	"errors"
	"testing"
	"time"
)

type memTrial struct {
	docs             map[string]int64
	lose             bool // one document of each lot
	prepare          error
	files            map[string][]byte
	loaded, erasures int
}

func (m *memTrial) Load(_ context.Context, c string, docs [][]byte) error {
	m.docs[c] += int64(len(docs))
	if m.lose {
		m.docs[c]--
	}
	m.loaded++
	return nil
}
func (m *memTrial) Count(_ context.Context, c string) (int64, error) { return m.docs[c], nil }
func (m *memTrial) Prepare(context.Context, int) error               { return m.prepare }
func (m *memTrial) Check(_ context.Context, files map[string][]byte) error {
	m.files = files
	return nil
}
func (m *memTrial) End(context.Context) error { m.erasures++; return nil }

func TestTrial(t *testing.T) {
	busy := errors.New("another one is running")
	for name, c := range map[string]struct {
		trial   memTrial
		start   error
		want    error // any error when anErr
		results int   // kept
		ok      bool  // the backup can be restored
	}{
		"good":          {results: 1, ok: true},
		"lost document": {trial: memTrial{lose: true}, want: anErr, results: 1},
		"broken index":  {trial: memTrial{prepare: errors.New("duplicate key")}, want: anErr, results: 1},
		"not started":   {start: busy, want: busy},
	} {
		t.Run(name, func(t *testing.T) {
			c.trial.docs = map[string]int64{}
			var kept []Tested
			s := &Service{Folder: &Folder{Dir: t.TempDir(), Now: func() time.Time { return day }},
				Setting: func() *Setting { return &Setting{Recipient: recipient, Keep: 3} },
				Content: func() (Content, error) { return testContent(t), nil },
				Trial: func(context.Context) (Trial, error) {
					if c.start != nil {
						return nil, c.start
					}
					return &c.trial, nil
				},
				Tested: func(_ context.Context, r Tested) error { kept = append(kept, r); return nil }}
			_, err := s.Test(t.Context(), nil)
			if (err != nil) != (c.want != nil) || c.want != nil && c.want != anErr && !errors.Is(err, c.want) {
				t.Errorf("error: %v", err)
			}
			if len(kept) != c.results || len(kept) == 1 && (kept[0].Err == nil) != c.ok {
				t.Errorf("kept: %+v", kept)
			}
			if c.start == nil && (c.trial.loaded == 0 || c.trial.erasures != 1) {
				t.Errorf("loaded %d times, erased %d times", c.trial.loaded, c.trial.erasures)
			}
			if c.ok && len(c.trial.files) == 0 {
				t.Error("the check did not get the files of the backup")
			}
			if list, _ := s.Folder.List(); len(list) != 1 {
				t.Errorf("the backup itself is kept whatever the test says: %v", list)
			}
			if s.Running() {
				t.Error("still running")
			}
		})
	}
}

var anErr = errors.New("any error")

func TestTrialPastItsGoal(t *testing.T) {
	s := &Service{Setting: func() *Setting { return &Setting{RTOMinutes: 5} }}
	if _, err := s.verdict(Tested{Took: 4 * time.Minute}); err != nil {
		t.Error(err)
	}
	if done, err := s.verdict(Tested{Took: 6 * time.Minute}); !errors.Is(err, ErrTooLong) || done == "" {
		t.Errorf("%q, %v", done, err)
	}
}
