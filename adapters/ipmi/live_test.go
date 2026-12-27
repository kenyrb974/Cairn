package ipmi

import (
	"encoding/json"
	"os"
	"testing"
)

// CAIRN_TEST_IPMI=127.0.0.1:9623 reads a real controller, or ipmi_sim, with
// CAIRN_TEST_IPMI_USER and CAIRN_TEST_IPMI_PASSWORD.
func TestLive(t *testing.T) {
	host := os.Getenv("CAIRN_TEST_IPMI")
	if host == "" {
		t.Skip("set CAIRN_TEST_IPMI to the address of a controller")
	}
	a, err := New(Options{Name: "live", Hosts: host, User: os.Getenv("CAIRN_TEST_IPMI_USER"), Password: os.Getenv("CAIRN_TEST_IPMI_PASSWORD")})
	if err != nil {
		t.Fatal(err)
	}
	list, err := a.Usage(t.Context())
	if err != nil || len(list) != 1 || !list[0].Checked {
		t.Fatalf("%v %v", list, err)
	}
	raw, _ := json.Marshal(list[0])
	t.Logf("%s", raw)
}
