package redfish

import (
	"encoding/json"
	"os"
	"testing"
)

// CAIRN_TEST_REDFISH="127.0.0.1:8443 sha256:..." reads a real controller, or
// the mock-up server of the DMTF, with CAIRN_TEST_REDFISH_USER and
// CAIRN_TEST_REDFISH_PASSWORD. It only reads.
func TestLive(t *testing.T) {
	hosts := os.Getenv("CAIRN_TEST_REDFISH")
	if hosts == "" {
		t.Skip("set CAIRN_TEST_REDFISH to the address and the fingerprint of a controller")
	}
	s, err := New(Options{Name: "live", Hosts: hosts, User: os.Getenv("CAIRN_TEST_REDFISH_USER"), Password: os.Getenv("CAIRN_TEST_REDFISH_PASSWORD")})
	if err != nil {
		t.Fatal(err)
	}
	list, err := s.Usage(t.Context())
	if err != nil || len(list) == 0 {
		t.Fatalf("%v %v", list, err)
	}
	raw, _ := json.MarshalIndent(list, "", " ")
	t.Logf("%s", raw)
}
