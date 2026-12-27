package snmp

import (
	"encoding/json"
	"os"
	"testing"
)

// CAIRN_TEST_SNMP=127.0.0.1:1161 reads a real server, with the community in
// CAIRN_TEST_SNMP_PASSWORD, or with v3 when CAIRN_TEST_SNMP_USER is set.
func TestLive(t *testing.T) {
	host := os.Getenv("CAIRN_TEST_SNMP")
	if host == "" {
		t.Skip("set CAIRN_TEST_SNMP to the address of a device")
	}
	a, err := New(Options{Name: "live", Hosts: host, User: os.Getenv("CAIRN_TEST_SNMP_USER"), Password: os.Getenv("CAIRN_TEST_SNMP_PASSWORD"),
		Privacy: os.Getenv("CAIRN_TEST_SNMP_PRIVACY")})
	if err != nil {
		t.Fatal(err)
	}
	list, err := a.Usage(t.Context())
	if err != nil || len(list) != 1 {
		t.Fatalf("%v %v", list, err)
	}
	raw, _ := json.Marshal(list[0])
	t.Logf("%s", raw)
}
