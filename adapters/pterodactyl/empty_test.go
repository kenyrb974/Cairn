package pterodactyl

import (
	"context"
	"path/filepath"
	"testing"
)

// The fixtures are real responses of a panel without any node or server:
// an empty panel is a valid inventory, not an error.
func TestCollectEmptyPanel(t *testing.T) {
	srv, calls := fakePanel(t, filepath.Join("..", "..", "testdata", "pterodactyl", "v1", "empty"))
	p, err := newTestAdapter(t, "pterodactyl", srv.URL).Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Servers) != 0 || len(p.Nodes) != 0 {
		t.Errorf("servers = %+v, nodes = %+v, want none", p.Servers, p.Nodes)
	}
	if len(*calls) != 2 {
		t.Errorf("calls = %q, want one page of servers and one of nodes", *calls)
	}
}
