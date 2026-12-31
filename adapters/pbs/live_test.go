package pbs

import (
	"os"
	"testing"
)

// CAIRN_TEST_PBS=https://127.0.0.1:8007 reads a throwaway server, with
// CAIRN_TEST_PBS_TOKEN (user@realm!name:secret) and its certificate in the
// file CAIRN_TEST_PBS_CA. It only reads.
func TestLive(t *testing.T) {
	addr := os.Getenv("CAIRN_TEST_PBS")
	if addr == "" {
		t.Skip("set CAIRN_TEST_PBS to the address of a Proxmox Backup Server")
	}
	a, err := New(Options{Name: "live", URL: addr, Token: os.Getenv("CAIRN_TEST_PBS_TOKEN"), CAFile: os.Getenv("CAIRN_TEST_PBS_CA")})
	if err != nil {
		t.Fatal(err)
	}
	p, err := a.Collect(t.Context())
	if err != nil || len(p.Backups) == 0 {
		t.Fatalf("%+v %v", p, err)
	}
	for _, b := range p.Backups {
		t.Logf("%s %s, %d bytes, verified %q, encrypted %v, protected %v, VM %q", b.Location, b.Name, b.Size, b.Verified, b.Encrypted, b.Protected, b.Hint.ID)
	}
}
