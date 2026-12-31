package portal

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// Warnings about consumption: each person chooses the limits of a service,
// and finds them passed in Mes notifications, by e-mail too if they want.

func (s *Server) alertsSave(w http.ResponseWriter, r *http.Request, v *visit) {
	id := r.PathValue("id")
	if v.view != nil && v.set.UsageAlerts {
		if _, ok := v.view.Service(id); ok {
			s.saveAlerts(w, r, v, id)
			return
		}
	}
	s.after(w, r, v, "", msg{}, store.ErrNotFound)
}

func (s *Server) saveAlerts(w http.ResponseWriter, r *http.Request, v *visit, id string) {
	a := tenant.UsageAlert{Service: id, Limits: map[string]int{}}
	for _, k := range tenant.AlertKinds {
		if text := strings.TrimSpace(r.PostFormValue(k)); text != "" {
			a.Limits[k], _ = strconv.Atoi(text) // 0 is refused below
		}
	}
	to := "/statistiques/" + id
	list, err := tenant.SetAlert(v.acc.UsageAlerts, a)
	if err != nil {
		s.redirect(w, r, v, to, &flash{Tone: "bad", Text: m(err.Error())})
		return
	}
	err = s.audited(r, v.acc.ID, "client.alerts", "client:"+v.acc.ID, id, func(ctx context.Context) error { return s.Store.SetClientAlerts(ctx, v.acc.ID, list) })
	s.after(w, r, v, to, m("Alertes enregistrées."), err)
}

// WatchUsage opens and closes the warnings of every customer who asked for
// some.
func (s *Server) WatchUsage(ctx context.Context) error {
	set, err := s.Store.PortalSettings(ctx)
	if err != nil || !set.Open || !set.UsageAlerts {
		return err
	}
	list, err := s.Store.ClientsToAlert(ctx)
	if err != nil {
		return err
	}
	var failed error
	for _, acc := range list {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.watchUsageOf(ctx, acc); err != nil {
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

func (s *Server) watchUsageOf(ctx context.Context, acc tenant.Account) error {
	v := &visit{acc: acc}
	accesses, err := tenant.ValidAccesses(ctx, s.Store, acc.ID, s.Now())
	if err != nil {
		return err
	}
	usage, read := map[string]tenant.Usage{}, false
	for _, a := range accesses {
		if !a.Can(tenant.SecStatistics) {
			continue
		}
		v.sess.access, v.view, v.spaces = a.ID, nil, nil
		if err := s.load(ctx, v); err != nil {
			return err
		}
		if v.view == nil {
			continue // unreadable for now: nothing changes for these services
		}
		read = true
		maps.Copy(usage, s.usageOf(ctx, a.Customer, v.view))
	}
	if !read && len(accesses) > 0 {
		return nil
	}
	if next, changed := acc.NextAlarms(usage, s.Now().UTC().Truncate(time.Millisecond)); changed {
		return s.Store.SetClientAlarms(ctx, acc.ID, next)
	}
	return nil
}

var alarmTexts = map[string][2]string{
	tenant.AlertCPU:    {"%s : le processeur dépasse %s.", "%s : le processeur a dépassé %s, jusqu'au %s."},
	tenant.AlertMemory: {"%s : la mémoire dépasse %s.", "%s : la mémoire a dépassé %s, jusqu'au %s."},
	tenant.AlertDisk:   {"%s : le disque dépasse %s.", "%s : le disque a dépassé %s, jusqu'au %s."},
}

// alarmNotices are the warnings about the services of this view.
func alarmNotices(v *visit) []notice {
	if !v.set.UsageAlerts || v.view == nil || !v.access.Rights.Can(tenant.SecStatistics) {
		return nil
	}
	var out []notice
	for _, x := range v.acc.UsageAlarms {
		sv, ok := v.view.Service(x.Service)
		text, known := alarmTexts[x.What]
		if !ok || !known {
			continue
		}
		kind, limit := "usage."+x.What, strconv.Itoa(x.Limit)+" %"
		n := notice{Key: kind + ":" + x.Service + ":" + strconv.FormatInt(x.Since.Unix(), 10), Kind: kind, Tone: "warn", At: x.Since, URL: "/statistiques/" + sv.ID, Text: m(text[0], sv.Name, limit)}
		if x.Until != nil {
			n.Tone, n.Text = "info", m(text[1], sv.Name, limit, *x.Until)
		}
		out = append(out, n)
	}
	return out
}
