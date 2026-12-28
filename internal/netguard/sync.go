package netguard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/agent"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// Path is where a console takes a Report and answers with a Plan.
const Path = "/api/v1/netguard"

// SyncEvery is how often a node asks. After Silent, the console tells it.
const (
	SyncEvery = 30 * time.Second
	Silent    = 10 * time.Minute
	MaxBytes  = 256 << 10
	maxTold   = 200
)

// Report is what a guard says of itself. Its numbers come from the node, which
// may lie: they are only shown.
type Report struct {
	Version    string    `json:"version" bson:"version"`
	At         time.Time `json:"at" bson:"at"` // the last round
	Enforce    bool      `json:"enforce" bson:"enforce"`
	Error      string    `json:"error,omitempty" bson:"error,omitempty"` // of the last round
	Containers int       `json:"containers" bson:"containers"`
	Pairs      int       `json:"pairs" bson:"pairs"`
	Missing    int       `json:"missing" bson:"missing"`
	Refused    []Refusal `json:"refused,omitempty" bson:"refused,omitempty"` // of the last day
}

// Clean cuts what is too long to be true.
func (r Report) Clean() Report {
	r.Version, r.Error = short(r.Version, 40), short(r.Error, 300)
	r.Refused = r.Refused[:min(len(r.Refused), maxTold)]
	for i := range r.Refused {
		x := &r.Refused[i]
		x.From, x.To, x.Protocol = short(x.From, 128), short(x.To, 128), short(x.Protocol, 8)
	}
	return r
}

func short(s string, n int) string {
	s = strings.ToValidUTF8(s, "")
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// Syncer brings the plan from a console and gives it the report. It has the
// network, and no right on the firewall nor on Docker.
type Syncer struct {
	PlanFile, StatusFile, Version string

	client *httpx.Client
	url    string
	last   Plan
}

func NewSyncer(console, token, caFile, version string) (*Syncer, error) {
	base, err := agent.ConsoleURL(console)
	if err != nil {
		return nil, err
	}
	if token = strings.TrimSpace(token); token == "" {
		return nil, errors.New("no token: create one in the console, on the page about the separation of containers")
	}
	c := httpx.New(map[string]string{"Authorization": "Bearer " + token, "User-Agent": "cairn-netguard/" + version})
	if caFile != "" {
		if err := c.WithCAFile(caFile); err != nil {
			return nil, err
		}
	}
	return &Syncer{client: c, url: base + Path, Version: version}, nil
}

// Sync does one exchange. The plan of before stays on any error.
func (s *Syncer) Sync(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, SyncEvery/2)
	defer cancel()
	var r Report
	if err := readJSON(s.StatusFile, &r); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		r = Report{Error: "the guard has not written its status yet"}
	}
	r.Version = s.Version
	var answer struct {
		Links *[]Link `json:"links"`
	}
	if err := s.client.Post(ctx, s.url, r.Clean(), &answer); err != nil {
		var status *httpx.StatusError
		if errors.As(err, &status) && status.Code == http.StatusUnauthorized {
			return fmt.Errorf("the console refuses this token: it was revoked or mistyped (%w)", err)
		}
		return err
	}
	if answer.Links == nil { // some other page answered: not the same as "no link"
		return errors.New("the console gave no plan")
	}
	p := Plan{*answer.Links}
	if err := p.Check(); err != nil {
		return fmt.Errorf("plan: %w", err)
	}
	if _, err := os.Stat(s.PlanFile); err == nil && reflect.DeepEqual(p, s.last) {
		return nil
	}
	if err := writeJSON(s.PlanFile, p); err != nil {
		return err
	}
	s.last = p
	return nil
}

func (s *Syncer) Run(ctx context.Context, logf func(string, ...any)) {
	first, failing := true, false
	for {
		err := s.Sync(ctx)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil && !failing:
			logf("no exchange with the console, the plan of before stays: %v", err)
		case err == nil && (failing || first):
			logf("plan received, %d link(s)", len(s.last.Links))
		}
		first, failing = first && err != nil, err != nil
		select {
		case <-ctx.Done():
			return
		case <-time.After(SyncEvery):
		}
	}
}

// tell leaves the status for the syncer.
func (g *Guard) tell(ctx context.Context, r Result, applied error) error {
	if g.StatusFile == "" {
		return nil
	}
	out := Report{At: time.Now().UTC(), Enforce: g.Enforce, Containers: r.Containers, Pairs: r.Pairs, Missing: r.Missing}
	if applied != nil {
		out.Error = applied.Error()
	}
	if list, err := g.Refusals(ctx); err == nil {
		out.Refused = list
	}
	raw, err := json.Marshal(out.Clean())
	if err != nil {
		return err
	}
	return writeJSON(g.StatusFile, json.RawMessage(raw))
}
