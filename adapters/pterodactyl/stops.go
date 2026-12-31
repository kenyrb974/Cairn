package pterodactyl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// stopWords are the console commands that turn a game server off, or
// restart it.
var stopWords = map[string]bool{"stop": true, "end": true, "quit": true, "exit": true, "shutdown": true, "restart": true, "reboot": true, "doexit": true}

func stopWord(command string) bool {
	word, _, _ := strings.Cut(strings.TrimLeft(strings.TrimSpace(command), "/^"), " ")
	return stopWords[strings.ToLower(word)]
}

const (
	activityPage = 100
	// stopTime is how long a server may take to obey a schedule.
	stopTime = 2 * time.Minute
)

// StopCause reads what people did with a server, then its schedules: GET
// /api/client/servers/{uuid}/activity and /schedules, with the client key.
// Only the moment and the kind of each act are read: neither who did it nor
// from where is kept. A start alone does not explain a stop.
func (a *Adapter) StopCause(ctx context.Context, ref core.SourceRef, from, to time.Time) (core.StopCause, error) {
	id, err := strconv.Atoi(ref.ID)
	if err != nil || ref != a.ref(id) {
		return "", core.ErrNotMine
	}
	if a.power == nil {
		return "", core.ErrNoPower
	}
	var one struct {
		Attributes server `json:"attributes"`
	}
	if err := a.http.GetJSON(ctx, a.baseURL+"/api/application/servers/"+ref.ID, &one); err != nil {
		return "", fmt.Errorf("server: %w", err)
	}
	srv := core.Server{Ref: ref, UUID: one.Attributes.UUID}
	for _, kind := range []string{"server:power.", "server:console.command"} {
		// Whole seconds, on the clock of the panel.
		asked, all, err := a.stopActs(ctx, srv, kind, from.Truncate(time.Second), to)
		if err != nil {
			return "", err
		}
		if asked {
			return core.StopAsked, nil
		}
		if !all {
			return "", errors.New("too many acts to read them all")
		}
	}
	planned, err := a.plannedStop(ctx, srv, from, to)
	if err != nil {
		return "", err
	}
	if planned {
		return core.StopPlanned, nil
	}
	return core.StopUnexpected, nil
}

// stopActs looks for an order to stop among the last acts of a kind. all
// tells whether the page reaches back to from.
func (a *Adapter) stopActs(ctx context.Context, srv core.Server, kind string, from, to time.Time) (asked, all bool, err error) {
	u, err := a.clientURL(srv, fmt.Sprintf("/activity?sort=-timestamp&per_page=%d&filter[event]=%s", activityPage, url.QueryEscape(kind)))
	if err != nil {
		return false, false, err
	}
	var out struct {
		Data []struct {
			Attributes struct {
				Event      string          `json:"event"`
				At         time.Time       `json:"timestamp"`
				Properties json.RawMessage `json:"properties"` // an object, or an empty list
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := a.power.GetJSON(ctx, u, &out); err != nil {
		return false, false, fmt.Errorf("activity: %w", err)
	}
	all = len(out.Data) < activityPage
	for _, x := range out.Data {
		at := x.Attributes
		if at.At.Before(from) {
			all = true
			continue
		}
		if at.At.After(to) {
			continue
		}
		switch at.Event {
		case "server:power.stop", "server:power.restart", "server:power.kill":
			return true, all, nil
		case "server:console.command":
			var typed struct {
				Command string `json:"command"`
			}
			if json.Unmarshal(at.Properties, &typed) == nil && stopWord(typed.Command) {
				return true, all, nil
			}
		}
	}
	return false, all, nil
}

// plannedStop tells whether a schedule that turns the server off ran.
// Pterodactyl does not write that among the acts. Only the end of the last
// run is known: Cairn asks a few minutes later.
func (a *Adapter) plannedStop(ctx context.Context, srv core.Server, from, to time.Time) (bool, error) {
	u, err := a.clientURL(srv, "/schedules")
	if err != nil {
		return false, err
	}
	var out struct {
		Data []struct {
			Attributes struct {
				LastRun       *time.Time `json:"last_run_at"`
				Running       bool       `json:"is_processing"`
				Relationships struct {
					Tasks struct {
						Data []struct {
							Attributes struct {
								Action  string `json:"action"`
								Payload string `json:"payload"`
								Offset  int    `json:"time_offset"` // seconds after the one before
							} `json:"attributes"`
						} `json:"data"`
					} `json:"tasks"`
				} `json:"relationships"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := a.power.GetJSON(ctx, u, &out); err != nil {
		return false, fmt.Errorf("schedules: %w", err)
	}
	for _, x := range out.Data {
		s := x.Attributes
		stops, length := false, time.Duration(0)
		for _, t := range s.Relationships.Tasks.Data {
			x := t.Attributes
			length += time.Duration(x.Offset) * time.Second
			stops = stops || x.Action == "power" && x.Payload != "start" || x.Action == "command" && stopWord(x.Payload)
		}
		switch {
		case !stops:
		case s.Running:
			return false, errors.New("a schedule is still running")
		case s.LastRun != nil && !s.LastRun.Add(-length-time.Minute).After(to) && !s.LastRun.Add(stopTime).Before(from):
			return true, nil
		}
	}
	return false, nil
}
