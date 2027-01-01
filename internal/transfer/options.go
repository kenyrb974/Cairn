package transfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// Skip is what a person does not want to copy: "logs", "world/region/*.tmp",
// "*.log". One with a folder in it is looked for from the root of the
// server, one without is looked for everywhere, and a folder goes with all it
// holds.
type Skip []string

const maxSkip = 50

// ParseSkip reads one pattern on each line.
func ParseSkip(text string) (Skip, error) {
	var out Skip
	for line := range strings.Lines(text) {
		p := strings.TrimSpace(strings.ReplaceAll(line, `\`, "/"))
		if p == "" {
			continue
		}
		rooted := strings.HasPrefix(p, "/")
		p = strings.Trim(path.Clean("/"+p), "/")
		if p == "" || matchesAll(p) {
			return nil, errors.New("cette liste laisserait tout de côté")
		}
		if _, err := path.Match(p, ""); err != nil || len(p) > 500 {
			return nil, fmt.Errorf("chemin mal écrit : %s", p[:min(len(p), 100)])
		}
		if rooted && !strings.Contains(p, "/") {
			p = "/" + p // only at the root
		}
		if out = append(out, p); len(out) > maxSkip {
			return nil, fmt.Errorf("pas plus de %d lignes", maxSkip)
		}
	}
	return out, nil
}

// matchesAll tells a pattern such as "*", "**" or "?*": names with nothing in
// common all match.
func matchesAll(pattern string) bool {
	for _, name := range []string{"0", "world", "Plugins", ".x", "é-_ é"} {
		if ok, _ := path.Match(pattern, name); !ok {
			return false
		}
	}
	return true
}

// Has says whether a file or a folder is left aside.
func (s Skip) Has(name string) bool {
	if len(s) == 0 {
		return false
	}
	for at := name; at != "." && at != "/"; at = path.Dir(at) {
		for _, p := range s {
			what := at
			switch rooted, ok := strings.CutPrefix(p, "/"); {
			case ok:
				p = rooted
			case !strings.Contains(p, "/"):
				what = path.Base(at)
			}
			if ok, _ := path.Match(p, what); ok {
				return true
			}
		}
	}
	return false
}

// Without takes them out of contents, and says how much that is.
func (s Skip) Without(c Contents) (files int, bytes int64) {
	for name, f := range c {
		if s.Has(name) {
			files++
			bytes += f.Size
			delete(c, name)
		}
	}
	return files, bytes
}

// Limiter keeps one transfer under a number of bytes a second, whatever it
// reads or sends.
type Limiter struct {
	rate int64
	mu   sync.Mutex
	next time.Time // when what was let through is paid for
}

// NewLimiter: 0 for no limit.
func NewLimiter(rate int64) *Limiter { return &Limiter{rate: rate} }

func (l *Limiter) wait(ctx context.Context, n int) error {
	l.mu.Lock()
	now := time.Now()
	if l.next.Before(now) {
		l.next = now
	}
	l.next = l.next.Add(time.Duration(float64(n) / float64(l.rate) * float64(time.Second)))
	d := l.next.Sub(now)
	l.mu.Unlock()
	if d < 20*time.Millisecond { // paid with the next ones
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type limited struct {
	io.Reader
	ctx context.Context
	l   *Limiter
}

func (r limited) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p[:min(int64(len(p)), max(r.l.rate/20, 1))])
	if n > 0 {
		if werr := r.l.wait(r.ctx, n); werr != nil {
			return n, werr
		}
	}
	return n, err
}

type limitedSource struct {
	core.Source
	l *Limiter
}

func (s limitedSource) OpenSnapshot(ctx context.Context, id string) (io.ReadCloser, error) {
	body, err := s.Source.OpenSnapshot(ctx, id)
	if err != nil {
		return nil, err
	}
	return struct {
		io.Reader
		io.Closer
	}{limited{body, ctx, s.l}, body}, nil
}

type limitedPlace struct {
	core.Place
	from limitedSource
}

func (p limitedPlace) OpenSnapshot(ctx context.Context, id string) (io.ReadCloser, error) {
	return p.from.OpenSnapshot(ctx, id)
}

func (p limitedPlace) Unpack(ctx context.Context, size int64, r io.Reader) error {
	return p.Place.Unpack(ctx, size, limited{r, ctx, p.from.l})
}

// Source and Place are the same ones, under the limit. They only copy: what
// else a panel can do is asked to the panel itself.
func (l *Limiter) Source(s core.Source) core.Source {
	if l.rate <= 0 {
		return s
	}
	return limitedSource{s, l}
}

func (l *Limiter) Place(p core.Place) core.Place {
	if l.rate <= 0 {
		return p
	}
	return limitedPlace{p, limitedSource{p, l}}
}

// Workspace says whether dir can hold one piece while it is made. Where the
// system does not say, it is tried.
func Workspace(dir string, piece int64) error {
	free, ok := FreeSpace(dir)
	if need := piece + 64<<20; ok && free < need {
		return fmt.Errorf("place insuffisante sur la machine de Cairn : il reste %s dans son dossier temporaire et il faut %s", Size(free), Size(need))
	}
	return nil
}
