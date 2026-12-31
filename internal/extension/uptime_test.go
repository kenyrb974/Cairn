package extension

import (
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

func TestPlausibleUptime(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		u  core.Usage
		ok bool
	}{
		{core.Usage{}, true}, {core.Usage{Uptime: time.Hour}, true}, {core.Usage{Down: true}, true},
		{core.Usage{Uptime: -time.Second}, false}, {core.Usage{Uptime: time.Hour, Down: true}, false},
	} {
		if err := plausible(c.u, now); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c.u, err)
		}
	}
}
