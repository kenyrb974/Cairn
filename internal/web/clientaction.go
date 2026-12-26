package web

import (
	"context"
	"errors"
	"runtime/debug"
	"time"

	"github.com/kenyrb974/cairn/internal/action"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// Actions of customers. The portal only leaves them in the database
// (tenant.Entry). Nothing it wrote is believed: the setting, the access, the
// service and its server are read again here, just before acting.

const (
	jobClient        = "client.action"
	clientActionTick = 2 * time.Second
)

var errRefusedToClient = errors.New("refusé : réglage, accès, service ou serveur partagé")

func (s *Server) registerClientActions() {
	s.Jobs.Register(jobs.Kind{Name: jobClient, Label: "Action demandée par un client", Perm: store.PermInfra, Pool: jobClient, Priority: 5, Plan: s.planClientAction})
}

// WatchClientActions puts the actions customers ask for in the queue, until
// ctx ends. Only one Cairn per database may run it.
func (s *Server) WatchClientActions(ctx context.Context) {
	ts, ok := s.portalStore()
	if !ok || s.Jobs == nil {
		return
	}
	if err := ts.InterruptEntries(ctx, true, s.Now().UTC()); err != nil && ctx.Err() == nil {
		s.Logf("actions des clients : %v", err)
	}
	t := time.NewTicker(clientActionTick)
	defer t.Stop()
	failing := false
	for {
		err := s.takeClientActions(ctx, ts)
		if err != nil && ctx.Err() == nil && !failing {
			s.Logf("actions des clients : %v", err)
		}
		failing = err != nil
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) takeClientActions(ctx context.Context, ts tenant.Store) (err error) {
	defer func() {
		if v := recover(); v != nil {
			s.Logf("actions des clients : erreur interne : %v\n%s", v, debug.Stack())
		}
	}()
	for {
		e, err := ts.TakeEntry(ctx, true, s.Now().UTC())
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		day, err := ts.ActionsOf(ctx, e.Customer)
		if err == nil {
			err = tenant.MayRestart(day, e.ID, e.Service, s.Now())
		}
		if err == nil {
			_, _, err = s.Jobs.Put(ctx, store.Job{Kind: jobClient, Subject: e.ID, By: "client:" + e.Account, Title: e.Customer})
		}
		if err != nil {
			s.Logf("action d'un client (%s) non lancée : %v", e.Customer, err)
			s.endClientAction(ctx, ts, e, tenant.EntryFailed, tenant.RestartRefused)
		}
	}
}

func (s *Server) endClientAction(ctx context.Context, ts tenant.Store, e tenant.Entry, state, message string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	now := s.Now().UTC().Truncate(time.Millisecond)
	e.State, e.Message, e.EndedAt = state, message, &now
	if err := ts.EndEntry(ctx, e); err != nil {
		s.Logf("action d'un client : résultat non enregistré : %v", err)
	}
}

func (s *Server) planClientAction(_ context.Context, j store.Job) ([]jobs.Step, error) {
	return []jobs.Step{{Key: "action", Label: "Redémarrer le serveur", About: j.Title, Run: func(ctx context.Context, pr *jobs.Progress) error {
		return s.runClientAction(ctx, j.Subject, pr.Note)
	}}}, nil
}

func (s *Server) runClientAction(ctx context.Context, id string, note func(string)) error {
	ts, ok := s.portalStore()
	if !ok {
		return errors.New("espace client indisponible")
	}
	e, err := ts.EntryByID(ctx, id)
	if err != nil {
		return err
	}
	// Never twice, nor long after the customer gave up waiting.
	if e.Extension != "" || e.State != tenant.EntryRunning || e.Over(s.Now()) {
		return errors.New("cette demande est déjà close")
	}
	server, err := s.clientServer(ctx, ts, e)
	if err != nil {
		s.endClientAction(ctx, ts, e, tenant.EntryFailed, tenant.RestartRefused)
		return err
	}
	_, err = s.restartNow(ctx, server, "client:"+e.Account, func(string) bool { return true })
	switch {
	case err == nil:
		s.endClientAction(ctx, ts, e, tenant.EntryDone, tenant.RestartSeen)
	case errors.Is(err, action.ErrStopped):
		note(restartErrorFR(err))
		s.endClientAction(ctx, ts, e, tenant.EntryDone, tenant.RestartStopped)
	case unsure(err):
		note(restartErrorFR(err))
		s.endClientAction(ctx, ts, e, tenant.EntryDone, tenant.RestartNotSeen)
	case errors.Is(err, action.ErrInUse): // nothing was sent
		s.endClientAction(ctx, ts, e, tenant.EntryFailed, tenant.RestartRefused)
		return errors.New(restartErrorFR(err))
	default:
		s.endClientAction(ctx, ts, e, tenant.EntryFailed, tenant.RestartFailed)
		return errors.New(restartErrorFR(err))
	}
	return nil
}

// clientServer is the server an action is about, if whoever asked for it may
// still do it now.
func (s *Server) clientServer(ctx context.Context, ts tenant.Store, e tenant.Entry) (string, error) {
	set, err := ts.PortalSettings(ctx)
	if err != nil {
		return "", err
	}
	a, err := ts.ClientAccess(ctx, e.Access)
	if err != nil {
		return "", err
	}
	valid, err := tenant.Valid(ctx, ts, a, s.Now())
	if err != nil {
		return "", err
	}
	if e.Form != tenant.ActionRestart || !set.Open || !set.Restart || !valid || a.Account != e.Account || a.Customer != e.Customer || !a.Can(tenant.SecRestart) {
		return "", errRefusedToClient
	}
	inv, _, err := s.loadInventory(ctx)
	if err != nil {
		return "", err
	}
	ix := tenant.NewIndex(inv, nil, nil)
	theirs, err := ix.View(a, s.Now())
	if err != nil {
		return "", err
	}
	if sv, ok := theirs.Service(e.Service); !ok || !sv.CanRestart() {
		return "", errRefusedToClient
	}
	// Seen whole: a collaborator may open only one of the services of a server.
	a.Rights = tenant.OwnerRights()
	whole, err := ix.View(a, s.Now())
	if err != nil {
		return "", err
	}
	if server := whole.ServerOf(inv, e.Service); server != "" {
		return server, nil
	}
	return "", errRefusedToClient
}
