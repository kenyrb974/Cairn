package extension

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	maxLogLine = 2000
	maxLogFile = 1 << 20 // then the file is set aside, once: 2 MiB per extension at most
	logRate    = 50.0    // lines per second
	logBurst   = 500.0
)

// logFile is the journal of one extension: what it writes on its standard
// error, and what Cairn notes about it. Never its token nor its settings.
type logFile struct {
	path string
	mu   sync.Mutex
	last string // the extension's last line, to explain a crash
}

func (l *logFile) add(now time.Time, who, line string) {
	line = strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		}
		if !unicode.IsPrint(r) { // no terminal sequence in the reader's screen
			return -1
		}
		return r
	}, strings.ToValidUTF8(line, "?"))
	if r := []rune(line); len(r) > maxLogLine {
		line = string(r[:maxLogLine]) + "…"
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if who == "extension" && strings.TrimSpace(line) != "" {
		l.last = line
	}
	if st, err := os.Stat(l.path); err == nil && st.Size() > maxLogFile {
		_ = os.Rename(l.path, l.path+".1")
	}
	f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return // a full disk must not stop the extension
	}
	defer f.Close()
	_, _ = io.WriteString(f, now.UTC().Format("2006-01-02T15:04:05Z")+" ["+who+"] "+line+"\n")
}

func (l *logFile) lastLine() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.last
}

// copyFrom reads the standard error until it closes. Lines beyond the rate
// are counted, not kept.
func (l *logFile) copyFrom(r io.Reader, now func() time.Time) {
	bucket := newBucket(logRate, logBurst)
	dropped := 0
	line := func(b []byte) {
		if !bucket.take(now()) {
			dropped++
			return
		}
		if dropped > 0 {
			l.add(now(), "cairn", "lignes non gardées, trop nombreuses : "+itoa(dropped))
			dropped = 0
		}
		l.add(now(), "extension", string(b))
	}
	var pending []byte
	buf := make([]byte, 8192)
	for {
		n, err := r.Read(buf)
		data := buf[:n]
		for len(data) > 0 {
			i := bytes.IndexByte(data, '\n')
			if i < 0 {
				if room := 4*maxLogLine - len(pending); room > 0 {
					pending = append(pending, data[:min(room, len(data))]...)
				}
				break
			}
			if room := 4*maxLogLine - len(pending); room > 0 {
				pending = append(pending, data[:min(room, i)]...)
			}
			line(bytes.TrimSuffix(pending, []byte("\r")))
			pending = pending[:0]
			data = data[i+1:]
		}
		if err != nil {
			if len(pending) > 0 {
				line(pending)
			}
			return
		}
	}
}

func logPath(dir, id string) string { return filepath.Join(dir, "logs", id+".log") }

// ReadLog returns the last lines of an extension's journal, oldest first.
func ReadLog(dir, id string, n int) ([]string, error) {
	if err := CheckID(id); err != nil {
		return nil, err
	}
	var all []byte
	for _, p := range []string{logPath(dir, id) + ".1", logPath(dir, id)} {
		b, err := os.ReadFile(p)
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		all = append(all, b...)
	}
	lines := strings.Split(strings.TrimSuffix(string(all), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil, nil
	}
	return lines[max(len(lines)-n, 0):], nil
}

// bucket is a token bucket.
type bucket struct {
	mu          sync.Mutex
	rate, burst float64
	left        float64
	at          time.Time
}

func newBucket(rate, burst float64) *bucket { return &bucket{rate: rate, burst: burst, left: burst} }

func (b *bucket) take(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.at.IsZero() {
		b.left = min(b.burst, b.left+b.rate*max(0, now.Sub(b.at).Seconds()))
	}
	b.at = now
	if b.left < 1 {
		return false
	}
	b.left--
	return true
}
