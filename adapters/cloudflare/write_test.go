package cloudflare

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

func TestSetRecord(t *testing.T) {
	rec := map[string]any{"id": "r", "type": "SRV", "name": "_minecraft._tcp.play.example.com", "ttl": 60, "comment": "kept",
		"data": map[string]any{"priority": 5, "weight": 7, "port": 25565, "target": "old.example.com"}}
	writes, code, cut := 0, 0, false
	var mu sync.Mutex // a request that was cut ends on its own
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/zones/z/dns_records/r" {
			t.Errorf("path %s", r.URL.Path)
		}
		if r.Method == http.MethodPatch {
			writes++
			if code != 0 {
				w.WriteHeader(code)
				return
			}
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			for k, v := range in {
				rec[k] = v
			}
			if cut {
				panic(http.ErrAbortHandler) // done, but nobody hears it
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": rec})
	}))
	defer srv.Close()
	a := New("cf", srv.URL, "tok", "")
	set := func(from, to core.DNSValue) error { return a.SetRecord(t.Context(), "z", "r", from, to) }
	old, now := core.DNSValue{Target: "old.example.com", Port: 25565}, core.DNSValue{Target: "new.example.com", Port: 25601}

	if err := set(core.DNSValue{Target: "else.example.com", Port: 1}, now); !errors.Is(err, core.ErrRecordChanged) || writes != 0 {
		t.Fatalf("a record that changed: %v, %d writes", err, writes)
	}
	code = http.StatusForbidden
	var se *httpx.StatusError
	if err := set(old, now); !errors.As(err, &se) {
		t.Errorf("a token that only reads: %v", err)
	}
	code, writes = 0, 0
	if err := set(old, now); err != nil {
		t.Fatal(err)
	}
	if d := rec["data"].(map[string]any); d["priority"] != 5.0 || d["weight"] != 7.0 || d["port"] != 25601.0 || d["target"] != "new.example.com" || rec["comment"] != "kept" {
		t.Errorf("%+v", rec)
	}
	if err := set(old, now); err != nil || writes != 1 {
		t.Errorf("already done: %v, %d writes", err, writes)
	}
	cut = true
	if err := set(now, old); err != nil {
		t.Errorf("done without an answer: %v", err)
	}
	cut = false
	code = http.StatusBadGateway // the record is as before
	se = nil
	if err := set(old, now); err == nil || errors.As(err, &se) {
		t.Errorf("an error that proves nothing, taken as a refusal: %v", err)
	}
	code = 0
	rec = map[string]any{"type": "A", "name": "play.example.com", "content": "203.0.113.1", "proxied": true}
	if err := set(core.DNSValue{Target: "203.0.113.1"}, core.DNSValue{Target: "203.0.113.2"}); err != nil || rec["content"] != "203.0.113.2" || rec["proxied"] != true {
		t.Errorf("%v %+v", err, rec)
	}
	rec = map[string]any{"type": "TXT", "content": "x"}
	if err := set(core.DNSValue{Target: "x"}, core.DNSValue{Target: "y"}); err == nil {
		t.Error("a TXT record")
	}
}
