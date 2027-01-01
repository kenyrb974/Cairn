package memory

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
)

// extensions is an in-memory store.ExtensionStore.
type extensions struct {
	extMu    sync.Mutex
	exts     map[string]store.Extension
	statuses map[string]store.ExtensionStatus
	data     map[string]map[string]json.RawMessage
	asked    []store.Proposal
	objects  map[string]store.ExtensionObjects
	events   map[string]store.ExtensionEvent
	cursor   time.Time
}

func cloneExtension(e store.Extension) store.Extension {
	e.Packages = slices.Clone(e.Packages)
	e.Granted, e.PreviousGranted = slices.Clone(e.Granted), slices.Clone(e.PreviousGranted)
	e.Config, e.Hooks = maps.Clone(e.Config), maps.Clone(e.Hooks)
	e.Rights = maps.Clone(e.Rights)
	for k, v := range e.Rights {
		e.Rights[k] = slices.Clone(v)
	}
	return e
}

func (s *extensions) Extensions(context.Context) ([]store.Extension, error) {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	var out []store.Extension
	for _, id := range slices.Sorted(maps.Keys(s.exts)) {
		out = append(out, cloneExtension(s.exts[id]))
	}
	return out, nil
}

func (s *extensions) ExtensionByID(_ context.Context, id string) (store.Extension, error) {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	e, ok := s.exts[id]
	if !ok {
		return e, store.ErrNotFound
	}
	return cloneExtension(e), nil
}

func (s *extensions) SaveExtension(_ context.Context, e store.Extension) (store.Extension, error) {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	if s.exts[e.ID].Rev != e.Rev {
		return e, store.ErrConflict
	}
	if s.exts == nil {
		s.exts = map[string]store.Extension{}
	}
	e.Rev++
	s.exts[e.ID] = cloneExtension(e)
	return e, nil
}

func (s *extensions) DeleteExtension(_ context.Context, id string) error {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	delete(s.exts, id)
	delete(s.statuses, id)
	delete(s.objects, id)
	delete(s.data, id)
	maps.DeleteFunc(s.events, func(_ string, e store.ExtensionEvent) bool { return e.Extension == id })
	s.asked = slices.DeleteFunc(s.asked, func(p store.Proposal) bool { return p.Extension == id })
	return nil
}

func (s *extensions) ExtensionStatuses(context.Context) (map[string]store.ExtensionStatus, error) {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	return maps.Clone(s.statuses), nil
}

func (s *extensions) SetExtensionStatus(_ context.Context, st store.ExtensionStatus) error {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	if _, ok := s.exts[st.ID]; !ok {
		return nil // uninstalled meanwhile
	}
	if s.statuses == nil {
		s.statuses = map[string]store.ExtensionStatus{}
	}
	s.statuses[st.ID] = st
	return nil
}

func (s *extensions) ExtensionObjects(_ context.Context, id string) (store.ExtensionObjects, error) {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	o, ok := s.objects[id]
	if !ok {
		return o, store.ErrNotFound
	}
	return o, nil
}

func (s *extensions) SetExtensionObjects(_ context.Context, o store.ExtensionObjects) error {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	if s.objects == nil {
		s.objects = map[string]store.ExtensionObjects{}
	}
	s.objects[o.ID] = o
	return nil
}

func (s *extensions) ExtensionData(_ context.Context, id, key string) (json.RawMessage, error) {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	v, ok := s.data[id][key]
	if !ok {
		return nil, store.ErrNotFound
	}
	return slices.Clone(v), nil
}

func (s *extensions) SetExtensionData(_ context.Context, id, key string, v json.RawMessage, max int) error {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	total := len(key) + len(v)
	for k, x := range s.data[id] {
		if k != key {
			total += len(k) + len(x)
		}
	}
	if total > max {
		return store.ErrQuota
	}
	if s.data == nil {
		s.data = map[string]map[string]json.RawMessage{}
	}
	if s.data[id] == nil {
		s.data[id] = map[string]json.RawMessage{}
	}
	s.data[id][key] = slices.Clone(v)
	return nil
}

func (s *extensions) DeleteExtensionData(_ context.Context, id, key string) error {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	delete(s.data[id], key)
	return nil
}

func (s *extensions) ExtensionKeys(_ context.Context, id, prefix string, limit int) ([]string, error) {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	var out []string
	for _, k := range slices.Sorted(maps.Keys(s.data[id])) {
		if strings.HasPrefix(k, prefix) && len(out) < limit {
			out = append(out, k)
		}
	}
	return out, nil
}

func (s *extensions) AddProposal(_ context.Context, p store.Proposal) error {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	s.asked = append(s.asked, p)
	return nil
}

func (s *extensions) Proposals(_ context.Context, ext string, limit int) ([]store.Proposal, error) {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	var out []store.Proposal
	for _, p := range slices.Backward(s.asked) {
		if (ext == "" || p.Extension == ext) && len(out) < limit {
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *extensions) proposal(id string) (*store.Proposal, error) {
	i := slices.IndexFunc(s.asked, func(p store.Proposal) bool { return p.ID == id })
	if i < 0 {
		return nil, store.ErrNotFound
	}
	return &s.asked[i], nil
}

func (s *extensions) ProposalByID(_ context.Context, id string) (store.Proposal, error) {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	p, err := s.proposal(id)
	if err != nil {
		return store.Proposal{}, err
	}
	return *p, nil
}

func (s *extensions) ProposedBackups(_ context.Context, ext, target, customer string) ([]string, error) {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	var out []string
	for _, p := range s.asked {
		if p.Extension == ext && p.Action == store.ProposeBackup && p.Target == target && p.Customer == customer && p.Backup != "" {
			out = append(out, p.Backup)
		}
	}
	return out, nil
}

func (s *extensions) NoteProposal(_ context.Context, id, backup, problem string) error {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	p, err := s.proposal(id)
	if err != nil {
		return err
	}
	p.Backup, p.Problem = backup, problem
	return nil
}

func (s *extensions) NoteProposalWork(_ context.Context, id, job string) error {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	p, err := s.proposal(id)
	if err != nil {
		return err
	}
	p.Work = job
	return nil
}

func (s *extensions) DecideProposal(_ context.Context, id, state, by string, at time.Time) error {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	p, err := s.proposal(id)
	answer := state == store.ProposalRunning || state == store.ProposalRefused
	if err != nil || p.State != store.ProposalOpen && (answer || p.State != store.ProposalRunning) {
		return store.ErrConflict
	}
	p.State, p.DecidedBy, p.DecidedAt = state, by, &at
	return nil
}
