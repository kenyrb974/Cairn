package pterodactyl

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// The startup variables and the schedules of a server, through the Client API.
// The panel does not list the variables hidden from users.

type taskItem struct {
	Attributes struct {
		Sequence int    `json:"sequence_id"`
		Action   string `json:"action"`
		Payload  string `json:"payload"`
		Offset   int    `json:"time_offset"`
		Continue bool   `json:"continue_on_failure"`
	} `json:"attributes"`
}

type scheduleItem struct {
	Attributes struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
		Cron struct {
			Minute     string `json:"minute"`
			Hour       string `json:"hour"`
			DayOfMonth string `json:"day_of_month"`
			Month      string `json:"month"`
			DayOfWeek  string `json:"day_of_week"`
		} `json:"cron"`
		Active     bool `json:"is_active"`
		OnlyOnline bool `json:"only_when_online"`
		Relations  struct {
			Tasks struct {
				Data []taskItem `json:"data"`
			} `json:"tasks"`
		} `json:"relationships"`
	} `json:"attributes"`
}

func (p *place) Setup(ctx context.Context) (core.Setup, error) {
	var out core.Setup
	var vars struct {
		Data []struct {
			Attributes struct {
				Key      string  `json:"env_variable"`
				Default  string  `json:"default_value"`
				Value    *string `json:"server_value"`
				Editable bool    `json:"is_editable"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := p.a.power.GetJSON(ctx, p.url("/startup"), &vars); err != nil {
		return out, err
	}
	for _, v := range vars.Data {
		x := core.Variable{Key: v.Attributes.Key, Value: v.Attributes.Default, Editable: v.Attributes.Editable}
		if v.Attributes.Value != nil {
			x.Value = *v.Attributes.Value
		}
		out.Variables = append(out.Variables, x)
	}
	var list struct {
		Data []scheduleItem `json:"data"`
	}
	if err := p.a.power.GetJSON(ctx, p.url("/schedules"), &list); err != nil {
		return out, err
	}
	for _, it := range list.Data {
		at := it.Attributes
		s := core.Schedule{ID: strconv.Itoa(at.ID), Name: at.Name, Active: at.Active, OnlyOnline: at.OnlyOnline,
			Cron: core.Cron{Minute: at.Cron.Minute, Hour: at.Cron.Hour, DayOfMonth: at.Cron.DayOfMonth, Month: at.Cron.Month, DayOfWeek: at.Cron.DayOfWeek}}
		tasks := at.Relations.Tasks.Data
		slices.SortStableFunc(tasks, func(a, b taskItem) int {
			return cmp.Compare(a.Attributes.Sequence, b.Attributes.Sequence)
		})
		for _, t := range tasks {
			s.Tasks = append(s.Tasks, core.ScheduleTask{Action: t.Attributes.Action, Payload: t.Attributes.Payload, Offset: t.Attributes.Offset, Continue: t.Attributes.Continue})
		}
		out.Schedules = append(out.Schedules, s)
	}
	return out, nil
}

func (p *place) SetVariable(ctx context.Context, key, value string) error {
	return p.a.power.Put(ctx, p.url("/startup/variable"), map[string]string{"key": key, "value": value}, nil)
}

func scheduleBody(s core.Schedule, active bool) map[string]any {
	return map[string]any{"name": s.Name, "minute": s.Cron.Minute, "hour": s.Cron.Hour, "day_of_month": s.Cron.DayOfMonth,
		"month": s.Cron.Month, "day_of_week": s.Cron.DayOfWeek, "is_active": active, "only_when_online": s.OnlyOnline}
}

func (p *place) AddSchedule(ctx context.Context, s core.Schedule) (string, error) {
	var made scheduleItem
	if err := p.a.power.Post(ctx, p.url("/schedules"), scheduleBody(s, false), &made); err != nil {
		return "", err
	}
	if made.Attributes.ID == 0 {
		return "", errors.New("the panel gave no schedule")
	}
	id := strconv.Itoa(made.Attributes.ID)
	for _, t := range s.Tasks {
		err := p.a.power.Post(ctx, p.url("/schedules/"+id+"/tasks"), map[string]any{"action": t.Action, "payload": t.Payload, "time_offset": t.Offset, "continue_on_failure": t.Continue}, nil)
		if err != nil {
			c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			return "", errors.Join(err, p.DeleteSchedule(c, id))
		}
	}
	return id, nil
}

func (p *place) StartSchedule(ctx context.Context, s core.Schedule) error {
	return p.a.power.Post(ctx, p.url("/schedules/"+url.PathEscape(s.ID)), scheduleBody(s, true), nil)
}

func (p *place) DeleteSchedule(ctx context.Context, id string) error {
	err := p.a.power.Delete(ctx, p.url("/schedules/"+url.PathEscape(id)))
	var se *httpx.StatusError
	if errors.As(err, &se) && se.Code == http.StatusNotFound {
		return nil
	}
	return err
}
