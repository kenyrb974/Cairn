package extension

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Long works of the extensions. They are jobs like those of Cairn: seen and
// stopped in the same page, kept in the same queue. The extension does the
// work in its own process, with the permissions it always has.

const (
	JobKind       = "extension"        // run again only when a person asks
	JobKindResume = "extension.resume" // run again by itself
	JobKindAction = "extension.action" // never run again, see runAction
	JobKindBackup = "extension.backup" // the same, for hours: it keeps no restart waiting

	poolJobs    = "extension"
	jobTimeout  = 2 * time.Hour
	jobWait     = 2 * time.Minute // for the extension to run again
	jobGrace    = 10 * time.Second
	jobTries    = 3 // of a resumable work, in one run of the job
	jobsOpen    = 20
	jobsRead    = 50
	jobsScanned = 500
	maxJobKey   = 100
	maxJobArgs  = 16 << 10
	maxJobNote  = 300
	jobRate     = 1.0 / 30 // per second
	jobBurst    = 20.0
)

// JobPools is how many of the queue's places the extensions may take: the
// rest is for the operations of Cairn.
func JobPools() map[string]int { return map[string]int{poolJobs: 3} }

// jobReport receives the progress of a job under way.
type jobReport struct {
	ext string
	p   *jobs.Progress
}

// RegisterJobs lets the extensions use a queue. Call it before Run.
func (s *Supervisor) RegisterJobs(r *jobs.Runner) {
	s.jobs = r
	k := jobs.Kind{Name: JobKind, Label: "Travail d'une extension", Pool: poolJobs, Plan: s.planJob,
		// One at a time for each extension.
		Uses: func(_ context.Context, j store.Job) ([]string, error) {
			return []string{"extension:" + j.Extension}, nil
		}}
	r.Register(k)
	k.Name, k.AutoResume = JobKindResume, true
	r.Register(k)
	for _, name := range []string{JobKindAction, JobKindBackup} {
		r.Register(jobs.Kind{Name: name, Label: "Action demandée par une extension", Pool: name, Plan: s.planAction})
	}
}

// jobParts reads the subject: the extension, the name and the key.
func jobParts(j store.Job) (name, key string) {
	name, key, _ = strings.Cut(strings.TrimPrefix(j.Subject, j.Extension+"/"), "/")
	return name, key
}

func (m *Manifest) job(name string) (JobDecl, bool) {
	i := slices.IndexFunc(m.Jobs, func(j JobDecl) bool { return j.Name == name })
	if i < 0 {
		return JobDecl{}, false
	}
	return m.Jobs[i], true
}

// JobTitle is the name of a work in a language, or as it was when it
// started if the extension does not run any more.
func (s *Supervisor) JobTitle(j store.Job, lang string) string {
	if ses := s.session(j.Extension); ses != nil {
		name, _ := jobParts(j)
		if d, ok := ses.m.In(lang).job(name); ok {
			return d.Label
		}
	}
	return j.Title
}

func newJob(id string, d JobDecl, p protocol.JobStartParams, needs []string, by string) store.Job {
	j := store.Job{Kind: JobKind, Subject: id + "/" + p.Name + "/" + p.Key, By: by, Extension: id, Title: d.Label, Needs: needs, Args: string(p.Args)}
	if d.Resume {
		j.Kind = JobKindResume
	}
	return j
}

func (ses *session) startJob(ctx context.Context, p protocol.JobStartParams) (any, *protocol.Error) {
	q, id := ses.r.s.jobs, ses.r.ext.ID
	d, ok := ses.m.job(p.Name)
	switch {
	case q == nil:
		return nil, fail(protocol.CodeUnavailable, "this Cairn has no queue")
	case !ok:
		return nil, fail(protocol.CodeInvalidParams, "job not declared in jobs: "+cut(p.Name, 60))
	case len(p.Key) > maxJobKey || !utf8.ValidString(p.Key):
		return nil, fail(protocol.CodeInvalidParams, "key: 100 bytes at most")
	case len(p.Args) > maxJobArgs:
		return nil, fail(protocol.CodeQuota, "args larger than 16 KiB")
	}
	if len(p.Args) == 0 {
		p.Args = json.RawMessage("null")
	}
	j := newJob(id, d, p, ConsolePerms(ses.granted), "extension:"+id)
	ses.r.asking.Lock() // counted one at a time
	defer ses.r.asking.Unlock()
	open, err := q.Store.OpenJobs(ctx)
	if err != nil {
		return nil, ses.unavailable(err)
	}
	n := 0
	for _, o := range open {
		if o.Extension != id {
			continue
		}
		if o.Subject == j.Subject {
			return jobOf(o), nil
		}
		n++
	}
	if n >= jobsOpen {
		return nil, fail(protocol.CodeQuota, "too many jobs: 20 waiting at most")
	}
	if !ses.starts.take(ses.r.s.Now()) {
		return nil, fail(protocol.CodeRateLimited, "too many jobs started")
	}
	j, _, err = q.Put(ctx, j)
	if err != nil {
		return nil, ses.unavailable(err)
	}
	return jobOf(j), nil
}

func (ses *session) listJobs(ctx context.Context) (any, *protocol.Error) {
	q := ses.r.s.jobs
	out := protocol.Jobs{Jobs: []protocol.Job{}}
	if q == nil {
		return out, nil
	}
	list, err := q.Store.Jobs(ctx, jobsScanned)
	if err != nil {
		return nil, ses.unavailable(err)
	}
	for _, j := range list {
		if j.Extension == ses.r.ext.ID && len(out.Jobs) < jobsRead {
			out.Jobs = append(out.Jobs, jobOf(j))
		}
	}
	return out, nil
}

func (ses *session) cancelJob(ctx context.Context, id string) (any, *protocol.Error) {
	q, ext := ses.r.s.jobs, ses.r.ext.ID
	if q == nil {
		return nil, fail(protocol.CodeNotFound, "unknown job")
	}
	j, err := q.Store.JobByID(ctx, id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, ses.unavailable(err)
	}
	if err != nil || j.Extension != ext { // that of another one does not exist either
		return nil, fail(protocol.CodeNotFound, "unknown job")
	}
	err = q.Store.CancelJob(ctx, id, "extension:"+ext, ses.r.s.Now().UTC())
	if err != nil && !errors.Is(err, store.ErrConflict) { // it had ended
		return nil, ses.unavailable(err)
	}
	return struct{}{}, nil
}

func (ses *session) progress(p protocol.JobProgressParams) (any, *protocol.Error) {
	v, ok := ses.r.s.reports.Load(p.ID)
	if !ok || v.(*jobReport).ext != ses.r.ext.ID {
		return nil, fail(protocol.CodeNotFound, "this job is not under way")
	}
	if p.Done < 0 || p.Total < 0 || p.Total > 0 && p.Done > p.Total {
		return nil, fail(protocol.CodeInvalidParams, "done: between 0 and total")
	}
	r := v.(*jobReport).p
	if p.Note != "" {
		r.Note(cut(p.Note, maxJobNote))
	}
	r.Set(p.Done, p.Total)
	return struct{}{}, nil
}

func jobOf(j store.Job) protocol.Job {
	name, key := jobParts(j)
	out := protocol.Job{ID: j.ID, Name: name, Key: key, State: j.State, Note: j.Error, CreatedAt: j.CreatedAt, EndedAt: j.EndedAt}
	if len(j.Steps) > 0 {
		st := j.Steps[0]
		out.Done, out.Total = st.Done, st.Total
		if st.Note != "" {
			out.Note = st.Note
		}
	}
	return out
}

// --- the work --------------------------------------------------------------------------

// planJob has one step: only the extension knows the parts of its work.
func (s *Supervisor) planJob(_ context.Context, j store.Job) ([]jobs.Step, error) {
	_, key := jobParts(j)
	return []jobs.Step{{Key: "work", Label: "Travail de l'extension", About: key, Alone: true, Timeout: jobTimeout, Run: func(ctx context.Context, p *jobs.Progress) error {
		s.reports.Store(j.ID, &jobReport{j.Extension, p})
		defer s.reports.Delete(j.ID)
		return s.runJob(ctx, j)
	}}}, nil
}

// errJobGone: nothing will make this work possible by waiting.
var errJobGone = errors.New("l'extension est arrêtée, ou n'a plus ce travail")

func (s *Supervisor) runJob(ctx context.Context, j store.Job) error {
	name, key := jobParts(j)
	for try := 1; ; try++ {
		ses, err := s.awaitJob(ctx, j.Extension, name)
		if err != nil {
			return err
		}
		err = s.callJob(ctx, ses, protocol.JobParams{ID: j.ID, Name: name, Key: key, Args: json.RawMessage(j.Args), Attempt: j.Cuts + try})
		var said *protocol.Error
		if err == nil || ctx.Err() != nil || errors.As(err, &said) || j.Kind != JobKindResume || try == jobTries {
			return err
		}
		// Its program ended in the middle: once it is back, again.
		ses.r.log.add(s.Now(), "cairn", fmt.Sprintf("travail %s coupé, repris : %v", name, err))
	}
}

// awaitJob gives the extension time to start, after a restart of Cairn or of
// its own.
func (s *Supervisor) awaitJob(ctx context.Context, id, name string) (*session, error) {
	limit := time.NewTimer(jobWait)
	defer limit.Stop()
	look := time.NewTicker(100 * time.Millisecond)
	defer look.Stop()
	for {
		if ses := s.session(id); ses != nil && ses.conn.ctx.Err() == nil {
			if _, ok := ses.m.job(name); !ok || !ses.can(PermJobs) {
				return nil, errJobGone
			}
			return ses, nil
		}
		if e, err := s.Store.ExtensionByID(ctx, id); errors.Is(err, store.ErrNotFound) || err == nil && (!e.Enabled || e.RevokedAt != nil) {
			return nil, errJobGone
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-limit.C:
			return nil, ErrNotRunning
		case <-look.C:
		}
	}
}

// callJob waits for the end of the work. When ctx ends first, it tells the
// extension and leaves it a moment to finish properly.
func (s *Supervisor) callJob(ctx context.Context, ses *session, p protocol.JobParams) error {
	work, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	ended := make(chan error, 1)
	go func() { ended <- ses.conn.call(work, protocol.MethodJob, p, nil) }()
	select {
	case err := <-ended:
		return err
	case <-ctx.Done():
	}
	stop, cancelStop := context.WithTimeout(work, jobGrace)
	defer cancelStop()
	_ = ses.conn.call(stop, protocol.MethodJobStop, protocol.JobStopParams{ID: p.ID}, nil)
	select {
	case err := <-ended:
		return err
	case <-stop.Done():
		ses.r.log.add(s.Now(), "cairn", "le travail "+p.Name+" ne s'arrête pas : il a été abandonné, l'extension continue peut-être")
		return ctx.Err()
	}
}
