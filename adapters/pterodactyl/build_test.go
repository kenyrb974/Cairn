package pterodactyl

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
)

// The answers have the shape Pterodactyl 1.15 gives.
func TestBuild(t *testing.T) {
	free := `{"attributes":{"id":31,"ip":"10.0.0.2","port":25590,"assigned":false}},{"attributes":{"id":33,"ip":"10.0.0.1","port":25602,"assigned":false}},{"attributes":{"id":32,"ip":"10.0.0.1","port":25600,"assigned":false}}`
	var sent map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/application/servers/{id}", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"object":"server","attributes":{"id":`+r.PathValue("id")+`,"uuid":"u","name":"Alpha","description":"d","user":5,"node":2,"allocation":12,"egg":7,
			"limits":{"memory":1024,"swap":0,"disk":2048,"io":500,"cpu":100,"threads":null,"oom_disabled":true},"feature_limits":{"databases":null,"allocations":1,"backups":1},
			"container":{"startup_command":"./run","image":"ghcr.io/x:1","installed":1,"skip_scripts":false,"environment":{"QUERY_PORT":"25566","SLOTS":25565,"KEY":"secret","STARTUP":"./run","P_SERVER_UUID":"u"}},
			"relationships":{"allocations":{"data":[{"attributes":{"id":11,"ip":"10.0.0.1","port":25566,"assigned":true}},{"attributes":{"id":12,"ip":"10.0.0.1","port":25565,"assigned":true}}]}}}}`)
	})
	mux.HandleFunc("GET /api/application/nodes/2", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"attributes":{"id":2,"maintenance_mode":false,"memory":4096,"memory_overallocate":0,"disk":10000,"disk_overallocate":0,"allocated_resources":{"memory":1024,"disk":2048}}}`)
	})
	mux.HandleFunc("GET /api/application/nodes/2/allocations", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"attributes":{"id":12,"ip":"10.0.0.1","port":25565,"assigned":true}},`+free+`]}`)
	})
	mux.HandleFunc("POST /api/application/servers", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&sent)
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"object":"server","attributes":{"id":9,"name":"Beta","node":2}}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	a, err := New("p", "pterodactyl", srv.URL, "key", "")
	if err != nil {
		t.Fatal(err)
	}

	m, err := a.Mold(t.Context(), "3")
	if err != nil || m.Name != "Alpha" || m.MemoryMB != 1024 || m.Databases != -1 || m.Snapshots != 1 || !slices.Equal(m.Ports, []int{25565, 25566}) || len(m.Environment) != 3 {
		t.Fatalf("%+v, %v", m, err)
	}
	if room, err := a.NodeRoom(t.Context(), "2"); err != nil || room != (core.NodeRoom{Ports: 3, MemoryMB: 3072, DiskMB: 7952}) {
		t.Errorf("%+v, %v", room, err)
	}
	m.Name, m.MemoryMB, m.Snapshots, m.Follow = "Beta", 512, 2, []string{"QUERY_PORT"}
	made, ports, err := a.Build(t.Context(), m, "2")
	// Two ports of the same address, not the lowest of all.
	if err != nil || made.Ref.ID != "9" || !slices.Equal(ports, []int{25600, 25602}) {
		t.Fatalf("%+v, %v, %v", made, ports, err)
	}
	got, _ := json.Marshal(sent)
	const want = `{"allocation":{"additional":[33],"default":32},"description":"d","docker_image":"ghcr.io/x:1","egg":7,"environment":{"KEY":"secret","QUERY_PORT":"25602","SLOTS":"25565"},` +
		`"feature_limits":{"allocations":1,"backups":2,"databases":null},"limits":{"cpu":100,"disk":2048,"io":500,"memory":512,"oom_disabled":true,"swap":0,"threads":null},` +
		`"name":"Beta","oom_disabled":true,"skip_scripts":false,"start_on_completion":false,"startup":"./run","user":5}`
	if string(got) != want {
		t.Errorf("%s", got)
	}

	free, sent = `{"attributes":{"id":31,"ip":"10.0.0.2","port":25590,"assigned":false}}`, nil
	var no *core.Refusal
	if _, _, err := a.Build(t.Context(), m, "2"); !errors.As(err, &no) || sent != nil {
		t.Errorf("without enough ports: %v", err)
	}
}
