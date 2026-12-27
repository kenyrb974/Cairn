package web

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/transfer"
)

// The export of a whole server by the customer it belongs to. It is an export
// like those of the staff, in the same list, named after the entry that asked
// for it: the panel keeps it, and its download is one of a backup.

// exportedFor finds the export whose download e asks for, if it is one, ready,
// that the same account asked for. Its server is still to be compared.
func (s *Server) exportedFor(ctx context.Context, e tenant.Entry) (*store.Export, error) {
	if e.Form != tenant.ActionDownload || e.Backup == "" || s.transferStore() == nil {
		return nil, nil
	}
	x, err := s.transferStore().Export(ctx, e.Backup)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil || x.State != store.ExportReady || x.By != "client:"+e.Account {
		return nil, err
	}
	return &x, nil
}

func (s *Server) clientExport(ctx context.Context, ts tenant.Store, e tenant.Entry, inv *core.Inventory, server string, note func(string)) error {
	end := func(state, message string) { s.endClientAction(ctx, ts, e, state, message) }
	refuse := func(err error) error {
		end(tenant.EntryFailed, tenant.BackupRefused)
		return errors.New(backupErrorFR(err))
	}
	src, err := s.place(ctx, inv, server)
	if err != nil {
		return refuse(err)
	}
	if take := s.take(); take != nil {
		release, err := take(ctx, server)
		if err != nil {
			return refuse(err)
		}
		defer release()
	}
	st, err := src.State(ctx)
	switch {
	case err != nil:
		return refuse(err)
	case st.Busy:
		return refuse(transfer.ErrBusy)
	case st.Snapshots < 1:
		end(tenant.EntryFailed, tenant.BackupFull)
		return exportable(st)
	}
	name := server
	for _, sv := range inv.Servers {
		if sv.Ref.String() == server {
			name = sv.Name
		}
	}
	x := &exporting{s: s, src: src, e: store.Export{ID: e.ID, Server: server, Name: name, By: "client:" + e.Account, CreatedAt: s.Now().UTC(), State: store.ExportMaking,
		Keep: tenant.ExportDays, WithDatabases: takesBases(src)}}
	err = s.audited(ctx, x.e.By, "export.start", server, "export="+e.ID, func() error { return s.transferStore().AddExport(ctx, x.e) })
	if errors.Is(err, store.ErrConflict) {
		end(tenant.EntryFailed, tenant.ExportThere)
		return errors.New("Ce serveur a déjà une archive : supprime-la d'abord.")
	}
	if err != nil {
		return refuse(err)
	}
	if err := x.run(ctx); err != nil {
		end(tenant.EntryFailed, tenant.ExportFailed)
		err = errors.New(transferError(err))
		s.Alerts.ActionFailed(context.WithoutCancel(ctx), x.e.By, e.Form, server, err.Error())
		// Nobody will resume it: what it left would only be in the way.
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if left := s.closeExport(c, x.e, "Cairn", false); left != nil {
			note("Restes à supprimer dans Transferts : " + transferError(left))
		}
		return err
	}
	note(strings.Join(x.told(), " ; "))
	switch {
	case x.e.Databases > 0:
		end(tenant.EntryDone, tenant.ExportPartly)
	case len(x.e.Dumps) > 0:
		end(tenant.EntryDone, tenant.ExportWhole)
	default:
		end(tenant.EntryDone, tenant.ExportFiles)
	}
	return nil
}

// run does every step in one go.
func (x *exporting) run(ctx context.Context) error {
	quiet := func(int64) {}
	if x.e.WithDatabases {
		if err := x.dump(ctx, quiet); err != nil {
			return err
		}
	}
	if err := x.archive(ctx); err != nil {
		return err
	}
	if err := x.clean(ctx); err != nil {
		return err
	}
	return x.read(ctx, quiet)
}
