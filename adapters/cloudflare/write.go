package cloudflare

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

var _ core.RecordEditor = (*Adapter)(nil)

// liveRecord keeps the data of an SRV record whole: its priority and weight
// go back as they came.
type liveRecord struct {
	Type    string         `json:"type"`
	Name    string         `json:"name"`
	Content string         `json:"content"`
	Data    map[string]any `json:"data"`
}

type recordAnswer struct {
	Success bool `json:"success"`
	Errors  []struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
	Result liveRecord `json:"result"`
}

func (r recordAnswer) value() (core.DNSValue, error) {
	if !r.Success {
		if len(r.Errors) > 0 {
			return core.DNSValue{}, fmt.Errorf("cloudflare: %d %s", r.Errors[0].Code, r.Errors[0].Message)
		}
		return core.DNSValue{}, errors.New("cloudflare: unknown error")
	}
	switch r.Result.Type {
	case "A", "AAAA":
		return core.DNSValue{Target: r.Result.Content}, nil
	case "SRV":
		target, _ := r.Result.Data["target"].(string)
		port, _ := r.Result.Data["port"].(float64)
		if target == "" || port < 1 || port > 65535 {
			return core.DNSValue{}, errors.New("cloudflare: unreadable SRV record")
		}
		return core.DNSValue{Target: core.CleanHost(target), Port: uint16(port)}, nil
	}
	return core.DNSValue{}, fmt.Errorf("cloudflare: a record of type %q is not changed", r.Result.Type)
}

// SetRecord reads the record, checks that it leads where the caller saw it
// lead, then changes that only.
func (a *Adapter) SetRecord(ctx context.Context, zone, record string, from, to core.DNSValue) error {
	at := a.baseURL + "/zones/" + url.PathEscape(zone) + "/dns_records/" + url.PathEscape(record)
	read := func() (recordAnswer, core.DNSValue, error) {
		var r recordAnswer
		if err := a.http.GetJSON(ctx, at, &r); err != nil {
			return r, core.DNSValue{}, err
		}
		v, err := r.value()
		return r, v, err
	}
	live, now, err := read()
	switch {
	case err != nil:
		return err
	case now == to:
		return nil // already done
	case now != from:
		return core.ErrRecordChanged
	}
	change := map[string]any{"type": live.Result.Type, "name": live.Result.Name}
	if live.Result.Type == "SRV" {
		live.Result.Data["target"], live.Result.Data["port"] = to.Target, to.Port
		change["data"] = live.Result.Data
	} else {
		change["content"] = to.Target
	}
	var answer recordAnswer
	err = a.http.Patch(ctx, at, change, &answer)
	if err == nil {
		now, err = answer.value()
	}
	var refused *httpx.StatusError
	if err != nil && (!errors.As(err, &refused) || refused.Code >= 500) { // no answer: it may have been done
		_, v, rerr := read()
		if rerr != nil {
			return fmt.Errorf("cloudflare: nobody knows if the record changed: %v", err) // not wrapped: this is no refusal
		}
		now, err = v, nil
		if v == from {
			err = errors.New("cloudflare: the record did not change")
		}
	}
	if err == nil && now != to {
		err = fmt.Errorf("cloudflare: the record leads to %s", now)
	}
	return err
}
