package web

import (
	"cmp"
	"context"
	"errors"
	"runtime/debug"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/action"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// Actions of customers. The portal only leaves them in the database
// (tenant.Entry). Nothing it wrote is believed: the setting, the access, the
// service and its server are read again here, just before acting.

const (
	jobClient        = "client.action"
	jobClientBackup  = "client.backup" // long
	clientActionTick = 2 * time.Second
)

var errRefusedToClient = errors.New("refusé : réglage, accès, service ou serveur partagé")

func (s *Server) registerClientActions() {
	for _, name := range []string{jobClient, jobClientBackup} {
		s.Jobs.Register(jobs.Kind{Name: name, Label: "Action demandée par un client", Perm: store.PermInfra, Pool: name, Priority: 5, Plan: s.planClientAction})
	}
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
			err = tenant.MayAct(day, e.ID, e.Form, e.Service, s.Now())
		}
		kind := jobClient
		if tenant.Actions[e.Form].Takes > 0 {
			kind = jobClientBackup
		}
		if err == nil {
			_, _, err = s.Jobs.Put(ctx, store.Job{Kind: kind, Subject: e.ID, By: "client:" + e.Account, Title: e.Customer})
		}
		if err != nil {
			s.Logf("action d'un client (%s) non lancée : %v", e.Customer, err)
			s.endClientAction(ctx, ts, e, tenant.EntryFailed, refusal(e))
		}
	}
}

func refusal(e tenant.Entry) string {
	return cmp.Or(tenant.Actions[e.Form].Refused, tenant.RestartRefused)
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

var clientActionLabels = map[string]string{
	tenant.ActionRestart:  "Redémarrer le serveur",
	tenant.ActionBackup:   "Sauvegarder le serveur",
	tenant.ActionRestore:  "Restaurer une sauvegarde",
	tenant.ActionDownload: "Préparer un téléchargement",
	tenant.ActionExport:   "Exporter le serveur et ses bases de données",
	tenant.ActionLock:     "Protéger une sauvegarde",
	tenant.ActionUnlock:   "Retirer la protection d'une sauvegarde",
}

func (s *Server) planClientAction(ctx context.Context, j store.Job) ([]jobs.Step, error) {
	ts, ok := s.portalStore()
	if !ok {
		return nil, errors.New("espace client indisponible")
	}
	e, err := ts.EntryByID(ctx, j.Subject)
	if err != nil {
		return nil, err
	}
	// What works on the backups reserves its server, and must not keep the
	// others waiting for hours.
	return []jobs.Step{{Key: "action", Label: cmp.Or(clientActionLabels[e.Form], "Action inconnue"), About: j.Title, Alone: e.Form != tenant.ActionRestart, Timeout: tenant.Actions[e.Form].Takes,
		Run: func(ctx context.Context, pr *jobs.Progress) error { return s.runClientAction(ctx, j.Subject, pr.Note) }}}, nil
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
	inv, server, backup, err := s.clientServer(ctx, ts, e)
	if err != nil {
		s.endClientAction(ctx, ts, e, tenant.EntryFailed, refusal(e))
		return err
	}
	switch e.Form {
	case tenant.ActionRestart:
	case tenant.ActionExport:
		return s.clientExport(ctx, ts, e, inv, server, note)
	default:
		return s.clientBackup(ctx, ts, e, inv, server, backup, note)
	}
	_, err = s.restartNow(ctx, server, "client:"+e.Account, func(string) bool { return true })
	switch {
	case err == nil:
		s.endClientAction(ctx, ts, e, tenant.EntryDone, tenant.RestartSeen)
	case errors.Is(err, action.ErrStopped):
		note(restartErrorFR(err))
		s.endClientAction(ctx, ts, e, tenant.EntryDone, tenant.RestartStopped)
	case errors.Is(err, action.ErrDown):
		note(restartErrorFR(err))
		s.endClientAction(ctx, ts, e, tenant.EntryDone, tenant.RestartDown)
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

// linkLife is shorter than what the panels give: 15 minutes, 5 for a file
// kept on S3.
const linkLife = 4 * time.Minute

// clientBackup does what a customer asks of the backups of their server.
func (s *Server) clientBackup(ctx context.Context, ts tenant.Store, e tenant.Entry, inv *core.Inventory, server, backup string, note func(string)) error {
	end := func(state, message string) { s.endClientAction(ctx, ts, e, state, message) }
	place, err := s.vault(ctx, inv, server)
	if err != nil {
		end(tenant.EntryFailed, tenant.BackupRefused)
		return errors.New(backupErrorFR(err))
	}
	by := "client:" + e.Account
	run := action.BackupRunner{Server: server, Place: place, Runner: action.Runner{Store: s.Store, Actor: by, Now: func() time.Time { return s.Now().UTC() }, Take: s.take()}}
	done, failed, lost := tenant.BackupMade, tenant.BackupFailed, tenant.BackupUnsure
	up := false
	switch e.Form {
	case tenant.ActionBackup:
		_, err = run.Make(ctx, "Espace client "+s.Now().In(s.Loc).Format("02/01/2006 15:04"))
	case tenant.ActionRestore:
		done, failed, lost = tenant.RestoreDone, tenant.RestoreFailed, tenant.RestoreUnsure
		up, err = run.Restore(ctx, backup)
	case tenant.ActionDownload:
		done, failed, lost = tenant.BackupLink, tenant.BackupNoLink, tenant.BackupNoLink
		var link string
		if link, err = run.Link(ctx, backup); err == nil {
			until := s.Now().UTC().Add(linkLife).Truncate(time.Millisecond)
			e.Link, e.LinkUntil = link, &until
		}
	case tenant.ActionLock:
		done, failed, lost = tenant.BackupLocked, tenant.BackupLockNo, tenant.BackupLockNo
		err = run.Lock(ctx, backup, true)
	case tenant.ActionUnlock:
		done, failed, lost = tenant.BackupOpen, tenant.BackupLockNo, tenant.BackupLockNo
		err = run.Lock(ctx, backup, false)
	}
	switch {
	case err == nil && up:
		// The panel leaves a server stopped after a restore.
		if err := s.startAgain(ctx, server, by); err != nil {
			note("Restaurée. Démarrage du serveur : " + restartErrorFR(err))
			done = tenant.RestoreNotUp
		}
		end(tenant.EntryDone, done)
		return nil
	case err == nil:
		if e.Form == tenant.ActionRestore {
			done = tenant.RestoreOff
		}
		end(tenant.EntryDone, done)
		return nil
	case errors.Is(err, action.ErrInUse), errors.Is(err, action.ErrBusyServer), errors.Is(err, action.ErrTooSoon):
		end(tenant.EntryFailed, tenant.BackupRefused)
	case errors.Is(err, action.ErrFull):
		end(tenant.EntryFailed, tenant.BackupFull)
	case errors.Is(err, action.ErrNoBackup):
		end(tenant.EntryFailed, tenant.BackupGone)
	case errors.Is(err, core.ErrFailedThere) && e.Form == tenant.ActionRestore:
		end(tenant.EntryFailed, tenant.RestoreBroken)
	case errors.Is(err, action.ErrUnknownOutcome):
		end(tenant.EntryDone, lost)
	default:
		end(tenant.EntryFailed, failed)
	}
	err = errors.New(backupErrorFR(err))
	if e.Form != tenant.ActionDownload && ctx.Err() == nil {
		s.Alerts.ActionFailed(ctx, by, e.Form, server, err.Error())
	}
	return err
}

// startAgain waits for its turn: the restore itself did not keep the others.
func (s *Server) startAgain(ctx context.Context, server, by string) error {
	for tries := 0; !s.actionLock().TryLock(); tries++ {
		if tries == 120 {
			return errBusy
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	defer s.actionLock().Unlock()
	_, err := s.restartNow(ctx, server, by, func(string) bool { return true })
	return err
}

func backupErrorFR(err error) string {
	var no *core.Refusal
	switch {
	case errors.Is(err, action.ErrTooSoon):
		return tooOftenFR
	case errors.Is(err, action.ErrFull):
		return "Le serveur a déjà toutes les sauvegardes que son panel permet."
	case errors.Is(err, action.ErrNoBackup):
		return "Cette sauvegarde n'existe plus sur le panel, ou n'est pas de ce serveur."
	case errors.Is(err, action.ErrBusyServer):
		return "Le serveur est suspendu, ou son panel travaille déjà dessus."
	case errors.As(err, &no):
		return "Le système du serveur a refusé, rien n'a été fait : " + no.Reason
	case errors.Is(err, core.ErrFailedThere):
		return "Le panel a essayé, puis a échoué. Après une restauration, des fichiers peuvent manquer : regarde le serveur."
	case errors.Is(err, core.ErrUnconfirmed):
		return "Restauration terminée, mais le panel ne dit pas si elle a réussi : regarde les fichiers du serveur."
	case errors.Is(err, action.ErrUnknownOutcome):
		return "Demande acceptée par le panel, mais sa fin n'a pas été vue : regarde-le avant de recommencer."
	case errors.Is(err, action.ErrInUse), errors.Is(err, core.ErrNoPower):
		return restartErrorFR(err)
	}
	return transferError(err)
}

// clientServer is the server an action is about, and the number of its backup
// in the panel, if whoever asked for it may still do it now.
func (s *Server) clientServer(ctx context.Context, ts tenant.Store, e tenant.Entry) (inv *core.Inventory, server, backup string, err error) {
	set, err := ts.PortalSettings(ctx)
	if err != nil {
		return nil, "", "", err
	}
	a, err := ts.ClientAccess(ctx, e.Access)
	if err != nil {
		return nil, "", "", err
	}
	valid, err := tenant.Valid(ctx, ts, a, s.Now())
	if err != nil {
		return nil, "", "", err
	}
	if !set.Open || !tenant.May(set, a, e.Form) || !valid || a.Account != e.Account || a.Customer != e.Customer {
		return nil, "", "", errRefusedToClient
	}
	inv, _, err = s.loadInventory(ctx)
	if err != nil {
		return nil, "", "", err
	}
	ix := tenant.NewIndex(inv, nil, nil)
	theirs, err := ix.View(a, s.Now())
	if err != nil {
		return nil, "", "", err
	}
	sv, ok := theirs.Service(e.Service)
	if !ok || !sv.CanAct(e.Form) {
		return nil, "", "", errRefusedToClient
	}
	exported, err := s.exportedFor(ctx, e)
	if err != nil {
		return nil, "", "", err
	}
	if exported == nil && e.Form != tenant.ActionRestart && e.Form != tenant.ActionBackup && e.Form != tenant.ActionExport {
		_, ok := sv.Backup(e.Backup)
		i := slices.IndexFunc(inv.Backups, func(b core.Backup) bool { return tenant.BackupID(b.Ref) == e.Backup })
		if !ok || i < 0 {
			return nil, "", "", errRefusedToClient
		}
		backup = inv.Backups[i].Ref.ID
	}
	// Seen whole: a collaborator may open only one of the services of a server.
	a.Rights = tenant.OwnerRights()
	whole, err := ix.View(a, s.Now())
	if err != nil {
		return nil, "", "", err
	}
	if server := whole.ServerOf(inv, e.Service); server != "" && (exported == nil || exported.Server == server) {
		if exported != nil {
			backup = exported.Snapshot
		}
		return inv, server, backup, nil
	}
	return nil, "", "", errRefusedToClient
}
