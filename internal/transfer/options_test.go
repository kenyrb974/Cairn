package transfer

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestSkip(t *testing.T) {
	t.Parallel()
	s, err := ParseSkip("logs/\n\n  *.log \nworld/region/*.tmp\r\n/cache\ncrash-reports\\old\n")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{
		"logs": true, "logs/a/b.txt": true, "plugins/x/logs/a": true, "latest.log": true, "a/b/c.log": true, "a/b/c.log.txt": false,
		"world/region/r.tmp": true, "other/world/region/r.tmp": false, "world/region/r.mca": false,
		"cache/x": true, "plugins/cache/x": false, "crash-reports/old/1": true, "crash-reports/new": false, "server.properties": false, "mylogs/a": false,
	} {
		if s.Has(name) != want {
			t.Errorf("%s: %v", name, !want)
		}
	}
	c := Contents{"logs/a": {Size: 5}, "b": {Size: 7}}
	if n, size := s.Without(c); n != 1 || size != 5 || len(c) != 1 {
		t.Errorf("%d, %d, %v", n, size, c)
	}
	for _, bad := range []string{"/", ".", "*", "a[", "../..", strings.Repeat("a\n", 51), strings.Repeat("a", 501)} {
		if _, err := ParseSkip(bad); err == nil {
			t.Errorf("%.20q accepted", bad)
		}
	}
	if s, err := ParseSkip("../../etc"); err != nil || !s.Has("etc") { // stays in the server
		t.Errorf("%v, %v", s, err)
	}
}

func TestLimiter(t *testing.T) {
	t.Parallel()
	l := NewLimiter(1 << 20)
	start := time.Now()
	n, err := io.Copy(io.Discard, limited{bytes.NewReader(make([]byte, 300<<10)), t.Context(), l})
	if d := time.Since(start); err != nil || n != 300<<10 || d < 250*time.Millisecond || d > 3*time.Second {
		t.Errorf("%d bytes in %s, %v", n, d, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := io.Copy(io.Discard, limited{bytes.NewReader(make([]byte, 10<<20)), ctx, l}); err == nil {
		t.Error("goes on after the end")
	}
}

func TestWorkspace(t *testing.T) {
	t.Parallel()
	if err := Workspace(t.TempDir(), 1); err != nil {
		t.Error(err)
	}
	if _, ok := freeSpace(t.TempDir()); ok {
		if err := Workspace(t.TempDir(), 1<<60); err == nil {
			t.Error("an exbibyte")
		}
	}
}
