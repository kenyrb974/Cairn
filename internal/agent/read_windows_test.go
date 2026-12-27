package agent

import (
	"testing"
	"time"
)

// The machine that runs the tests is read for real.
func TestWindows(t *testing.T) {
	r, err := NewReader("v1")
	if err != nil {
		t.Fatal(err)
	}
	r.Read()
	time.Sleep(time.Second)
	out := r.Read()
	t.Logf("%+v", out)
	if out.CPU == nil || out.NetIn == nil || out.MemTotal < 1<<30 || out.MemUsed <= 0 || out.Uptime <= 0 || out.Host == "" || out.OS == "Windows" {
		t.Errorf("not all read: %+v", out)
	}
	if len(out.Disks) == 0 || out.Disks[0].Mount != "/" || out.Disks[0].Total < 10<<30 {
		t.Errorf("%+v", out.Disks)
	}
	if got := out.Clean(); len(got.Disks) != len(out.Disks) || got.CPU == nil || got.MemTotal != out.MemTotal {
		t.Errorf("the console would drop some: %+v", got)
	}
}
