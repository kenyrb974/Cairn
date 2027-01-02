package transfer

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// fakeTuner keeps the setup of one server.
type fakeTuner struct {
	core.Setup
	n      int
	refuse string // a variable or a schedule the panel does not want
	cut    int    // fails once, at this write
}

func (f *fakeTuner) now() core.Setup { return f.Setup }

type tuner struct{ *fakeTuner }

func (f tuner) Setup(context.Context) (core.Setup, error) {
	return core.Setup{Variables: slices.Clone(f.Variables), Schedules: slices.Clone(f.Schedules)}, nil
}

var errCut = errors.New("connection lost")

func (f tuner) write(name string) error {
	if f.cut--; f.cut == 0 {
		return errCut
	}
	if name == f.refuse {
		return &httpx.StatusError{Code: http.StatusUnprocessableEntity}
	}
	return nil
}

func (f tuner) SetVariable(_ context.Context, key, value string) error {
	if err := f.write(key); err != nil {
		return err
	}
	f.Variables[slices.IndexFunc(f.Variables, func(v core.Variable) bool { return v.Key == key })].Value = value
	return nil
}

func (f tuner) AddSchedule(_ context.Context, s core.Schedule) (string, error) {
	if err := f.write(s.Name); err != nil {
		return "", err
	}
	f.n++
	s.ID, s.Active = strconv.Itoa(100+f.n), false
	f.Schedules = append(f.Schedules, s)
	return s.ID, nil
}

func (f tuner) StartSchedule(_ context.Context, s core.Schedule) error {
	f.Schedules[slices.IndexFunc(f.Schedules, func(x core.Schedule) bool { return x.ID == s.ID })].Active = true
	return nil
}

func (f tuner) DeleteSchedule(_ context.Context, id string) error {
	f.Schedules = slices.DeleteFunc(f.Schedules, func(x core.Schedule) bool { return x.ID == id })
	return nil
}

// twoAMinute makes two schedules a minute, like Pterodactyl and Pelican.
type twoAMinute struct {
	tuner
	made []time.Time
}

func (l *twoAMinute) AddSchedule(ctx context.Context, s core.Schedule) (string, error) {
	if n := len(l.made); n >= 2 && time.Since(l.made[n-2]) < time.Minute {
		return "", &httpx.StatusError{Code: http.StatusTooManyRequests}
	}
	l.made = append(l.made, time.Now())
	return l.tuner.AddSchedule(ctx, s)
}

// TestCopySchedulesWaits: a server may have more schedules than the panel
// makes in a minute.
func TestCopySchedulesWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var src core.Setup
		for _, n := range []string{"a", "b", "c", "d", "e"} {
			src.Schedules = append(src.Schedules, core.Schedule{Name: n})
		}
		var u Undo
		did, left, err := CopySetup(t.Context(), src, &twoAMinute{tuner: tuner{&fakeTuner{}}}, Choice{Schedules: true}, &u, func() error { return nil })
		if err != nil || len(left) != 0 || did.Schedules != 5 {
			t.Errorf("%+v, %+v, %v", did, left, err)
		}
	})
}

func setups() (core.Setup, tuner, core.Setup) {
	v := func(k, val string) core.Variable { return core.Variable{Key: k, Value: val, Editable: true} }
	src := core.Setup{
		Variables: []core.Variable{v("VERSION", "1.21"), v("RCON_PASSWORD", "from"), v("QUERY_PORT", "1"), v("ONLY_HERE", "x"), v("LOCKED", "a")},
		Schedules: []core.Schedule{
			{ID: "1", Name: "Restart", Cron: core.Cron{Minute: "0", Hour: "5"}, Active: true, Tasks: []core.ScheduleTask{{Action: "power", Payload: "restart"}}},
			{ID: "2", Name: "Old", Cron: core.Cron{Minute: "1"}},
			{ID: "3", Name: "Common", Cron: core.Cron{Minute: "2"}, Active: true},
		},
	}
	locked := v("LOCKED", "b")
	locked.Editable = false
	dst := core.Setup{
		Variables: []core.Variable{v("VERSION", "1.20"), v("RCON_PASSWORD", "to"), v("QUERY_PORT", "2"), locked},
		Schedules: []core.Schedule{{ID: "9", Name: "Common", Cron: core.Cron{Minute: "2"}}, {ID: "8", Name: "Restart", Cron: core.Cron{Minute: "9"}}},
	}
	before := core.Setup{Variables: slices.Clone(dst.Variables), Schedules: slices.Clone(dst.Schedules)}
	return src, tuner{&fakeTuner{Setup: dst}}, before
}

func sameSetup(a, b core.Setup) bool {
	return slices.Equal(a.Variables, b.Variables) && slices.EqualFunc(a.Schedules, b.Schedules, func(x, y core.Schedule) bool {
		return x.ID == y.ID && x.Active == y.Active && x.Same(y)
	})
}

func TestCopySetup(t *testing.T) {
	src, dst, before := setups()
	if got, locked := Differ(src, dst.now()); !slices.Equal(got, []string{"VERSION", "RCON_PASSWORD", "QUERY_PORT"}) || !slices.Equal(locked, []string{"LOCKED"}) {
		t.Errorf("differ: %v, %v", got, locked)
	}
	var u Undo
	keep := func() error { return nil }
	did, left, err := CopySetup(t.Context(), src, dst, Choice{Every: true, Schedules: true}, &u, keep)
	if err != nil || did != (Carried{2, 2}) || len(left) != 2 || left[0].Name != "ONLY_HERE" || left[1].Name != "LOCKED" {
		t.Fatalf("%+v, %+v, %v", did, left, err)
	}
	if dst.Variables[1].Value != "from" || dst.Variables[2].Value != "2" {
		t.Errorf("%+v", dst.Variables)
	}
	if len(dst.Schedules) != 4 || slices.ContainsFunc(dst.Schedules, func(s core.Schedule) bool { return s.Active }) {
		t.Errorf("schedules start before the decision: %+v", dst.Schedules)
	}

	// Again changes nothing more, and counts the same.
	if did, _, err = CopySetup(t.Context(), src, dst, Choice{Every: true, Schedules: true}, &u, keep); err != nil || did != (Carried{2, 2}) || len(dst.Schedules) != 4 {
		t.Errorf("again: %+v, %v, %d schedules", did, err, len(dst.Schedules))
	}
	if _, err := StartSchedules(t.Context(), dst, u); err != nil || !dst.Schedules[2].Active || dst.Schedules[3].Active {
		t.Errorf("started: %+v, %v", dst.Schedules, err)
	}
	if left, err := PutBack(t.Context(), dst, u); err != nil || len(left) != 0 || !sameSetup(dst.now(), before) {
		t.Errorf("not as before: %+v, %+v, %v", dst.now(), left, err)
	}
}

// TestCopySetupCut: whatever the write that fails, going on ends the copy
// once, and going back leaves nothing.
func TestCopySetupCut(t *testing.T) {
	for cut := 1; cut <= 4; cut++ {
		for _, resume := range []bool{true, false} {
			src, dst, before := setups()
			dst.cut = cut
			var u Undo
			keep := func() error { return nil }
			want := Choice{Variables: []string{"VERSION", "QUERY_PORT"}, Schedules: true}
			if _, _, err := CopySetup(t.Context(), src, dst, want, &u, keep); !errors.Is(err, errCut) {
				t.Fatalf("cut %d: %v", cut, err)
			}
			if resume {
				if did, left, err := CopySetup(t.Context(), src, dst, want, &u, keep); err != nil || did != (Carried{2, 2}) || len(left) != 0 || len(dst.Schedules) != 4 {
					t.Errorf("cut %d: %+v, %+v, %v", cut, did, left, err)
				}
			}
			if _, err := PutBack(t.Context(), dst, u); err != nil || !sameSetup(dst.now(), before) {
				t.Errorf("cut %d, resumed %v: %+v, %v", cut, resume, dst.now(), err)
			}
		}
	}
}

// TestCopySetupForgotten: Cairn died after the panel made a schedule and
// before it was written down.
func TestCopySetupForgotten(t *testing.T) {
	src, dst, before := setups()
	var u Undo
	saves := 0
	die := func() error {
		if saves++; saves == 2 {
			u.Made = nil
			return errCut
		}
		return nil
	}
	if _, _, err := CopySetup(t.Context(), src, dst, Choice{Schedules: true}, &u, die); !errors.Is(err, errCut) {
		t.Fatal(err)
	}
	if did, _, err := CopySetup(t.Context(), src, dst, Choice{Schedules: true}, &u, die); err != nil || did.Schedules != 2 || len(dst.Schedules) != 4 {
		t.Errorf("%+v, %v, %+v", did, err, dst.Schedules)
	}
	if _, err := PutBack(t.Context(), dst, u); err != nil || !sameSetup(dst.now(), before) {
		t.Errorf("%+v, %v", dst.now(), err)
	}
}

// TestPutBackTells: the same, but nobody resumed.
func TestPutBackTells(t *testing.T) {
	_, dst, _ := setups()
	u := Undo{Ready: true, Had: []string{"9"}}
	if left, err := PutBack(t.Context(), dst, u); err != nil || len(left) != 1 || left[0].Name != "Restart" || len(dst.Schedules) != 2 {
		t.Errorf("%+v, %v", left, err)
	}
}

func TestCopySetupRefused(t *testing.T) {
	src, dst, _ := setups()
	dst.refuse = "Restart"
	var u Undo
	did, left, err := CopySetup(t.Context(), src, dst, Choice{Schedules: true}, &u, func() error { return nil })
	if err != nil || did.Schedules != 1 || len(left) != 1 || left[0].Name != "Restart" {
		t.Errorf("%+v, %+v, %v", did, left, err)
	}
}

func TestOwn(t *testing.T) {
	for key, want := range map[string]bool{"SERVER_PORT": true, "QUERYPORT": true, "RCON_PORT": true, "SERVER_IP": true, "PORT_QUERY": true,
		"HOSTNAME": false, "VERSION": false, "SUPPORT": true, "SCRIPT": false, "RCON_PASSWORD": false} {
		if Own(key) != want {
			t.Errorf("%s: %v", key, !want)
		}
	}
}
