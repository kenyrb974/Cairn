package store

import (
	"context"
	"time"
)

const (
	JobQueued      = "queued"
	JobRunning     = "running"
	JobDone        = "done"
	JobFailed      = "failed" // at least one step
	JobCanceled    = "canceled"
	JobInterrupted = "interrupted" // Cairn stopped, and it cannot go on by itself
)

// JobAge is how long an ended job stays in the history.
const JobAge = 90 * 24 * time.Hour

// Job is a long work done in the background, step by step.
type Job struct {
	ID        string    `json:"id" bson:"_id"`
	Kind      string    `json:"kind" bson:"kind"`
	Subject   string    `json:"subject,omitempty" bson:"subject,omitempty"` // what it works on, for its kind
	By        string    `json:"by" bson:"by"`
	State     string    `json:"state" bson:"state"`
	Steps     []JobStep `json:"steps,omitempty" bson:"steps,omitempty"`
	CreatedAt time.Time `json:"created_at" bson:"created_at"`
	QueuedAt  time.Time `json:"queued_at" bson:"queued_at"` // its place in the queue
	// NotBefore keeps it waiting until then.
	NotBefore *time.Time `json:"not_before,omitempty" bson:"not_before,omitempty"`
	StartedAt *time.Time `json:"started_at,omitempty" bson:"started_at,omitempty"`
	EndedAt   *time.Time `json:"ended_at,omitempty" bson:"ended_at,omitempty"`
	CancelBy  string     `json:"cancel_by,omitempty" bson:"cancel_by,omitempty"`
	Cuts      int        `json:"cuts,omitempty" bson:"cuts,omitempty"` // times it was found running after a crash
	Error     string     `json:"error,omitempty" bson:"error,omitempty"`

	// Of an extension only.
	Extension string   `json:"extension,omitempty" bson:"extension,omitempty"`
	Title     string   `json:"title,omitempty" bson:"title,omitempty"` // as its manifest says it
	Needs     []string `json:"needs,omitempty" bson:"needs,omitempty"` // console permissions, all of them, to see it
	Args      string   `json:"-" bson:"args,omitempty"`                // JSON, for the extension
}

// Open: waiting or running.
func (j Job) Open() bool { return j.State == JobQueued || j.State == JobRunning }

// JobStep uses the states of a job; "" while it was not tried.
type JobStep struct {
	Key   string `json:"key" bson:"key"`
	Label string `json:"label" bson:"label"`
	About string `json:"about,omitempty" bson:"about,omitempty"` // a name: never translated
	State string `json:"state,omitempty" bson:"state,omitempty"`
	Note  string `json:"note,omitempty" bson:"note,omitempty"` // the result, or the error
	Done  int    `json:"done,omitempty" bson:"done,omitempty"`
	Total int    `json:"total,omitempty" bson:"total,omitempty"` // 0: unknown
	// Since and First are the beginning of the count: they give its speed.
	Since *time.Time `json:"since,omitempty" bson:"since,omitempty"`
	First int        `json:"first,omitempty" bson:"first,omitempty"`
}

// Remaining estimates the time left at the speed seen so far. It says
// nothing while that would be a guess.
func (s JobStep) Remaining(now time.Time) (time.Duration, bool) {
	if s.State != JobRunning || s.Since == nil || s.Done <= s.First || s.Done >= s.Total {
		return 0, false
	}
	spent := now.Sub(*s.Since)
	if spent < 10*time.Second {
		return 0, false
	}
	left := spent.Seconds() * float64(s.Total-s.Done) / float64(s.Done-s.First)
	if left > (30 * 24 * time.Hour).Seconds() {
		return 0, false
	}
	return time.Duration(left * float64(time.Second)), true
}

// JobStore holds the queue and the history. Any console adds, cancels and
// resumes; only the Cairn that does the background work starts and saves.
type JobStore interface {
	AddJob(ctx context.Context, j Job) error
	JobByID(ctx context.Context, id string) (Job, error)                // ErrNotFound
	Jobs(ctx context.Context, limit int) ([]Job, error)                 // newest first
	OpenJobs(ctx context.Context) ([]Job, error)                        // in the order of the queue
	StartJob(ctx context.Context, id string, at time.Time) (Job, error) // ErrConflict unless queued
	// SaveJob writes the steps, state, end, cuts and error of a job that is
	// still running (ErrConflict otherwise), and returns who canceled it.
	SaveJob(ctx context.Context, j Job) (canceledBy string, err error)
	// CancelJob ends a waiting job at once and asks a running one to stop.
	// ErrConflict once it ended.
	CancelJob(ctx context.Context, id, by string, at time.Time) error
	// ResumeJob puts an ended job that is not done back in the queue.
	ResumeJob(ctx context.Context, id, by string, at time.Time) error
}
