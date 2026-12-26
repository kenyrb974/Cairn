package tenant_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/tenant"
)

func TestMayRestart(t *testing.T) {
	now := time.Now()
	at := func(ago time.Duration, service, state, message string) tenant.Entry {
		return tenant.Entry{ID: fmt.Sprint(ago, service), Form: tenant.ActionRestart, Service: service, State: state, Message: message, CreatedAt: now.Add(-ago)}
	}
	var many []tenant.Entry
	for i := range 10 {
		many = append(many, at(time.Duration(10+i)*time.Minute, "b", tenant.EntryDone, tenant.RestartSeen))
	}
	for name, c := range map[string]struct {
		day  []tenant.Entry
		own  string
		want error
	}{
		"nothing before":            {nil, "", nil},
		"just before":               {[]tenant.Entry{at(time.Minute, "a", tenant.EntryDone, tenant.RestartSeen)}, "", tenant.ErrTooSoon},
		"failed just before":        {[]tenant.Entry{at(time.Minute, "a", tenant.EntryFailed, tenant.RestartFailed)}, "", tenant.ErrTooSoon},
		"refused before":            {[]tenant.Entry{at(time.Minute, "a", tenant.EntryFailed, tenant.RestartRefused)}, "", nil},
		"another service":           {[]tenant.Entry{at(time.Minute, "b", tenant.EntryDone, "")}, "", nil},
		"six minutes ago":           {[]tenant.Entry{at(6*time.Minute, "a", tenant.EntryDone, "")}, "", nil},
		"waiting, portal":           {[]tenant.Entry{at(0, "a", tenant.EntryWaiting, "")}, "", tenant.ErrTooSoon},
		"waiting behind, console":   {[]tenant.Entry{at(0, "a", tenant.EntryWaiting, "")}, "mine", nil},
		"ten in the hour":           {many, "", tenant.ErrTooOften},
		"its own entry, and no one": {[]tenant.Entry{at(0, "a", tenant.EntryRunning, "")}, "0sa", nil},
	} {
		if err := tenant.MayRestart(c.day, c.own, "a", now); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
