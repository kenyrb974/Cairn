package cli

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAlertTestCommand(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
	}))
	defer srv.Close()
	cfg := filepath.Join(t.TempDir(), "cairn.json")
	os.WriteFile(cfg, []byte(`{"sources":[],"alerts":{"channels":[{"type":"webhook","name":"ops","url_env":"CAIRN_TEST_HOOK"}]}}`), 0o600)
	var out bytes.Buffer
	err := Run([]string{"alert", "test", "-config", cfg}, Env{Out: &out, Err: &out, Getenv: func(k string) string {
		if k == "CAIRN_TEST_HOOK" {
			return srv.URL + "/secret"
		}
		return ""
	}})
	if err != nil || !strings.Contains(out.String(), "ops") || !strings.Contains(out.String(), "envoyé") {
		t.Fatalf("%v: %s", err, out.String())
	}
	if !strings.Contains(got, `"kind":"test"`) {
		t.Errorf("webhook body: %s", got)
	}

	os.WriteFile(cfg, []byte(`{"sources":[]}`), 0o600)
	if err := Run([]string{"alert", "test", "-config", cfg}, Env{Out: &out, Err: &out, Getenv: func(string) string { return "" }}); err == nil || !strings.Contains(err.Error(), "alerts") {
		t.Errorf("no channel: %v", err)
	}
}
