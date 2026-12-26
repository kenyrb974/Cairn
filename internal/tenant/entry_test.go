package tenant_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/tenant"
)

func TestMayAct(t *testing.T) {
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
		if err := tenant.MayAct(c.day, c.own, tenant.ActionRestart, "a", now); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestMayActOnBackups(t *testing.T) {
	now := time.Now()
	at := func(ago time.Duration, form, state, message string) []tenant.Entry {
		return []tenant.Entry{{ID: "e", Form: form, Service: "a", State: state, Message: message, CreatedAt: now.Add(-ago)}}
	}
	for name, c := range map[string]struct {
		day    []tenant.Entry
		action string
		want   error
	}{
		"just made":                   {at(time.Minute, tenant.ActionBackup, tenant.EntryDone, tenant.BackupMade), tenant.ActionBackup, tenant.ErrBackupSoon},
		"made, restored":              {at(time.Minute, tenant.ActionBackup, tenant.EntryDone, tenant.BackupMade), tenant.ActionRestore, nil},
		"no room, one was deleted":    {at(time.Minute, tenant.ActionBackup, tenant.EntryFailed, tenant.BackupFull), tenant.ActionBackup, nil},
		"still being made, long":      {at(2*time.Hour, tenant.ActionBackup, tenant.EntryRunning, ""), tenant.ActionBackup, tenant.ErrBackupSoon},
		"being made, restore":         {at(time.Hour, tenant.ActionBackup, tenant.EntryRunning, ""), tenant.ActionRestore, tenant.ErrBackupSoon},
		"being restored, backup":      {at(time.Hour, tenant.ActionRestore, tenant.EntryRunning, ""), tenant.ActionBackup, tenant.ErrBackupSoon},
		"being made, download":        {at(time.Hour, tenant.ActionBackup, tenant.EntryRunning, ""), tenant.ActionDownload, nil},
		"never taken":                 {at(time.Hour, tenant.ActionBackup, tenant.EntryWaiting, ""), tenant.ActionBackup, nil},
		"downloaded, another at once": {at(time.Second, tenant.ActionDownload, tenant.EntryDone, tenant.BackupLink), tenant.ActionDownload, nil},
		"restarted, backup":           {at(time.Second, tenant.ActionRestart, tenant.EntryRunning, ""), tenant.ActionBackup, nil},
	} {
		if err := tenant.MayAct(c.day, "", c.action, "a", now); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
