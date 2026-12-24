//go:build unix

package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

type syncBuffer struct {
	mu sync.Mutex
	sb strings.Builder
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sb.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sb.String()
}

type closeStore struct {
	*memory.Store
	closed chan struct{}
}

func (c closeStore) Close(context.Context) error { close(c.closed); return nil }

// systemd and Docker stop a service with SIGTERM: Cairn must return by
// itself and close its store. It also reports what a brutal stop left.
func TestSIGTERMStopsCleanly(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "cairn.json")
	os.WriteFile(cfg, []byte(`{"sources":[],"store":{"type":"mongo","uri_env":"M","database":"cairn"}}`), 0o600)
	st := closeStore{memory.New(), make(chan struct{})}
	st.AppendAudit(context.Background(), store.AuditEvent{Time: time.Now(), Actor: "keny", Action: "suspend", Target: "whmcs:w:7", Step: store.StepIntent, OpID: "x"})
	log := &syncBuffer{}
	done := make(chan error, 1)
	go func() {
		done <- Run([]string{"web", "-config", cfg, "-listen", "127.0.0.1:0", "-refresh", "1m"}, Env{
			In: strings.NewReader(""), Out: log, Err: log, Getenv: func(string) string { return "x" },
			OpenStore: func(context.Context, *config.Config) (store.Store, error) { return st, nil },
		})
	}()
	for end := time.Now().Add(20 * time.Second); !strings.Contains(log.String(), "console Cairn sur"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not started:\n%s", log)
		}
	}
	syscall.Kill(os.Getpid(), syscall.SIGTERM)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("still running:\n%s", log)
	}
	select {
	case <-st.closed:
	default:
		t.Error("store not closed")
	}
	if !strings.Contains(log.String(), "whmcs:w:7") {
		t.Errorf("interrupted action not reported:\n%s", log)
	}
}

// The portal stops the same way, and closes its store too.
func TestPortalSIGTERM(t *testing.T) {
	st := closeStore{memory.New(), make(chan struct{})}
	log := &syncBuffer{}
	done := make(chan error, 1)
	go func() {
		done <- Run([]string{"portal", "-config", portalConfig(t), "-listen", "127.0.0.1:0"}, Env{
			In: strings.NewReader(""), Out: log, Err: log, Getenv: func(k string) string { return map[string]string{"M": "x"}[k] },
			OpenStore: func(context.Context, *config.Config) (store.Store, error) { return st, nil },
		})
	}()
	for end := time.Now().Add(20 * time.Second); !strings.Contains(log.String(), "espace client fermé"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not started:\n%s", log)
		}
	}
	syscall.Kill(os.Getpid(), syscall.SIGTERM)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("still running:\n%s", log)
	}
	<-st.closed
}
