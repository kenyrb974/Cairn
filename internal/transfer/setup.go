package transfer

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// The startup variables and the schedules of a server, carried after its files.

// maxSchedules: more than that is not a setup made by a person.
const maxSchedules = 50

var ownAddress = regexp.MustCompile(`(^|_)(PORTS?|IP|HOST|ADDR|ADDRESS)(_|$)|PORT$`)

// Own tells the variables that belong to one server, such as its port:
// they are not carried unless a person chose them one by one.
func Own(key string) bool { return ownAddress.MatchString(key) }

// Differ names the variables of dst that the copy would change, and those
// it would change if the panel allowed it.
func Differ(src, dst core.Setup) (out, locked []string) {
	for _, v := range src.Variables {
		switch i := find(dst, v.Key); {
		case i < 0 || dst.Variables[i].Value == v.Value:
		case dst.Variables[i].Editable:
			out = append(out, v.Key)
		default:
			locked = append(locked, v.Key)
		}
	}
	return out, locked
}

func find(s core.Setup, key string) int {
	return slices.IndexFunc(s.Variables, func(v core.Variable) bool { return v.Key == key })
}

// Choice is what a person wants carried.
type Choice struct {
	Variables []string
	Every     bool // all the variables but the ones of Own
	Schedules bool
}

// Undo is what it takes to put the setup back. It holds values: keep it sealed.
type Undo struct {
	Ready bool              // Old and Had were read, before any change
	Old   map[string]string // values before
	Had   []string          // the schedules of the target before
	Made  []core.Schedule   // their identifier at the target, Active as at the source
	// Databases were made by Cairn at the target.
	Databases []MadeDatabase
}

// Left is something that was not carried, or not put back.
type Left struct {
	Name string `json:"name" bson:"name"`
	Why  string `json:"why" bson:"why"`
}

// Carried counts what was.
type Carried struct{ Variables, Schedules int }

// refused tells an answer about this one thing from a failure that may pass.
func refused(err error) (string, bool) {
	var se *httpx.StatusError
	if !errors.As(err, &se) {
		return "", false
	}
	switch se.Code {
	case http.StatusForbidden, http.StatusUnauthorized:
		return "la clé n'en a pas le droit, ou la limite du panel est atteinte", true
	case http.StatusBadRequest, http.StatusUnprocessableEntity, http.StatusNotFound:
		return "refusé par le panel", true
	}
	return "", false
}

// CopySetup carries the setup. The schedules it makes are paused: two
// servers must not do the same work while a person tries the copy. save
// keeps u, before each change that needs it. An error means: run it again.
func CopySetup(ctx context.Context, src core.Setup, dst core.Tuner, want Choice, u *Undo, save func() error) (did Carried, left []Left, err error) {
	now, err := dst.Setup(ctx)
	if err != nil {
		return did, nil, err
	}
	keys := want.Variables
	if want.Every {
		keys = nil
		for _, v := range src.Variables {
			if !Own(v.Key) {
				keys = append(keys, v.Key)
			}
		}
	}
	if !u.Ready {
		u.Old = map[string]string{}
		for _, v := range now.Variables {
			if slices.Contains(keys, v.Key) {
				u.Old[v.Key] = v.Value
			}
		}
		for _, s := range now.Schedules {
			u.Had = append(u.Had, s.ID)
		}
		u.Ready = true
		if err := save(); err != nil {
			return did, nil, err
		}
	}
	for _, key := range keys {
		i, j := find(src, key), find(now, key)
		switch {
		case i < 0:
			left = append(left, Left{key, "n'existe plus au départ"})
			continue
		case j < 0:
			left = append(left, Left{key, "n'existe pas à l'arrivée"})
			continue
		case now.Variables[j].Value == src.Variables[i].Value:
			continue
		case !now.Variables[j].Editable:
			left = append(left, Left{key, "le panel ne permet pas de la changer"})
			continue
		}
		err := dst.SetVariable(ctx, key, src.Variables[i].Value)
		if why, ok := refused(err); ok {
			left = append(left, Left{key, why})
		} else if err != nil {
			return did, left, err
		}
	}
	if want.Schedules {
		if len(src.Schedules) > maxSchedules {
			return did, left, fmt.Errorf("plus de %d tâches planifiées au départ", maxSchedules)
		}
		more, err := copySchedules(ctx, src, now, dst, u, save)
		left = append(left, more...)
		if err != nil {
			return did, left, err
		}
	}

	// Only what the panel shows now counts.
	if now, err = dst.Setup(ctx); err != nil {
		return did, left, err
	}
	for _, key := range keys {
		i, j := find(src, key), find(now, key)
		if i < 0 || j < 0 || slices.ContainsFunc(left, func(l Left) bool { return l.Name == key }) {
			continue
		}
		if now.Variables[j].Value != src.Variables[i].Value {
			left = append(left, Left{key, "le panel a gardé une autre valeur"})
		} else if u.Old[key] != src.Variables[i].Value {
			did.Variables++
		}
	}
	for _, m := range u.Made {
		if slices.ContainsFunc(now.Schedules, func(s core.Schedule) bool { return s.ID == m.ID && s.Same(m) }) {
			did.Schedules++
		} else {
			left = append(left, Left{m.Name, "le panel a gardé une autre valeur"})
		}
	}
	return did, left, nil
}

func copySchedules(ctx context.Context, src, now core.Setup, dst core.Tuner, u *Undo, save func() error) (left []Left, err error) {
	made := func(id string) bool {
		return slices.ContainsFunc(u.Made, func(m core.Schedule) bool { return m.ID == id })
	}
	for _, s := range src.Schedules {
		there := false
		for _, o := range now.Schedules {
			switch {
			case slices.Contains(u.Had, o.ID) || made(o.ID):
				there = there || o.Same(s)
			case o.Name == s.Name && !o.Active:
				// Made by an earlier run that was cut before it could say so.
				if err := dst.DeleteSchedule(ctx, o.ID); err != nil {
					return left, err
				}
			}
		}
		if there {
			continue
		}
		id, err := patiently(ctx, func() (string, error) { return dst.AddSchedule(ctx, s) })
		if why, ok := refused(err); ok {
			left = append(left, Left{s.Name, why})
			continue
		} else if err != nil {
			return left, err
		}
		s.ID = id
		u.Made = append(u.Made, s)
		if err := save(); err != nil {
			return left, err
		}
	}
	return left, nil
}

// StartSchedules ends the pause of those that were active at the source.
func StartSchedules(ctx context.Context, dst core.Tuner, u Undo) (left []Left, err error) {
	for _, m := range u.Made {
		if !m.Active {
			continue
		}
		err := dst.StartSchedule(ctx, m)
		if why, ok := refused(err); ok {
			left = append(left, Left{m.Name, why})
		} else if err != nil {
			return left, err
		}
	}
	return left, nil
}

// PutBack undoes CopySetup, as often as needed.
func PutBack(ctx context.Context, dst core.Tuner, u Undo) (left []Left, err error) {
	now, err := dst.Setup(ctx)
	if err != nil {
		return nil, err
	}
	for _, v := range now.Variables {
		old, ok := u.Old[v.Key]
		if !ok || old == v.Value || !v.Editable {
			continue
		}
		err := dst.SetVariable(ctx, v.Key, old)
		if why, ok := refused(err); ok {
			left = append(left, Left{v.Key, why})
		} else if err != nil {
			return left, err
		}
	}
	for _, m := range u.Made {
		if err := dst.DeleteSchedule(ctx, m.ID); err != nil {
			if why, ok := refused(err); ok {
				left = append(left, Left{m.Name, why})
				continue
			}
			return left, err
		}
	}
	for _, x := range now.Schedules {
		made := slices.ContainsFunc(u.Made, func(m core.Schedule) bool { return m.ID == x.ID })
		if u.Ready && !x.Active && !made && !slices.Contains(u.Had, x.ID) {
			left = append(left, Left{x.Name, "tâche en pause apparue depuis la copie : supprime-la si elle ne sert pas"})
		}
	}
	return left, nil
}
