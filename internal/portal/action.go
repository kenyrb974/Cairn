package portal

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// Actions of a customer. The portal has no way to act: it leaves the action
// in the database, where the console checks it again and does it.

type actionState struct {
	Form    string
	Offered bool // this access may do it now
	Busy    bool
	Last    *flash
	Link    string // to a download, for who asked for it
	Page    string // to look again
	At      time.Time
}

func may(set tenant.Settings, a tenant.Access, action string) bool {
	return tenant.May(set, a, action)
}

func (s *Server) actionsOf(ctx context.Context, customer string) []tenant.Entry {
	list, err := s.Store.ActionsOf(ctx, customer)
	if err != nil {
		s.Logf("portal: actions (are the rights of deploy/mongo-portal.js up to date?): %v", err)
	}
	return list
}

// restartOf: nil when this access never restarts anything.
func (s *Server) restartOf(ctx context.Context, set tenant.Settings, a tenant.Access, sv tenant.Service) *actionState {
	if !may(set, a, tenant.ActionRestart) || sv.Server == nil || sv.Server.Machine != "" && slices.Contains(sv.Server.Cannot, core.DoesRestart) {
		return nil
	}
	st := s.lastOf(s.actionsOf(ctx, a.Customer), sv, a.Account, func(e tenant.Entry) bool { return e.Form == tenant.ActionRestart })
	st.Offered = sv.CanAct(tenant.ActionRestart)
	return &st
}

// lastOf is the newest of these actions on a service.
func (s *Server) lastOf(list []tenant.Entry, sv tenant.Service, account string, which func(tenant.Entry) bool) (st actionState) {
	for _, e := range list {
		if e.Service != sv.ID || !which(e) {
			continue
		}
		st.Form, st.At = e.Form, e.CreatedAt
		if st.Busy = !e.Over(s.Now()); !st.Busy {
			st.Last = actionResult(e)
			if st.Link = s.linkOf(e, account); st.Link == "" && e.Message == tenant.BackupLink {
				st.Last = nil // too late, or someone else's
			}
		}
		break
	}
	return st
}

// linkOf: "" once it is over, and for anyone but who asked.
func (s *Server) linkOf(e tenant.Entry, account string) string {
	if e.Link == "" || e.Account != account || e.LinkUntil == nil || !s.Now().Before(*e.LinkUntil) {
		return ""
	}
	return e.Link
}

func actionResult(e tenant.Entry) *flash {
	switch {
	case e.Message == "": // stopped on the way, or nobody took it
		return &flash{Tone: "warn", Text: m("Cette demande n'a pas pu être suivie jusqu'au bout. Regardez l'état de votre serveur avant de recommencer.")}
	case e.State != tenant.EntryDone:
		return &flash{Tone: "bad", Text: m(e.Message)}
	}
	switch e.Message {
	case tenant.RestartNotSeen, tenant.RestartStopped, tenant.RestartDown, tenant.BackupUnsure, tenant.RestoreNotUp, tenant.RestoreUnsure, tenant.ExportPartly:
		return &flash{Tone: "warn", Text: m(e.Message)}
	}
	return &flash{Tone: "ok", Text: m(e.Message)}
}

// sendAction leaves an action to the console. The status is 0 when it was
// left; otherwise err is for the customer.
func (s *Server) sendAction(r *http.Request, set tenant.Settings, a tenant.Access, action string, sv tenant.Service, backup, by string) (tenant.Entry, int, error) {
	ctx, now := r.Context(), s.Now().UTC().Truncate(time.Millisecond)
	if !tenant.Actions[action].Allowed(set) || !sv.CanAct(action) {
		return tenant.Entry{}, http.StatusConflict, errors.New(tenant.Actions[action].Refused)
	}
	e := tenant.Entry{ID: tenant.NewID(), Customer: a.Customer, Form: action, Lang: s.langOf(r), Account: a.Account, Access: a.ID, Service: sv.ID, Backup: backup,
		State: tenant.EntryWaiting, CreatedAt: now, ExpiresAt: now.Add(tenant.EntryTTL)}
	day, err := s.Store.ActionsOf(ctx, a.Customer)
	if err == nil {
		if err := tenant.MayAct(day, "", action, sv.ID, now); err != nil {
			return e, http.StatusTooManyRequests, err
		}
		detail := "service " + sv.Name
		if backup != "" {
			detail += ", sauvegarde " + backup
		}
		about := ""
		if b, ok := sv.Backup(backup); ok {
			about = b.Name
		}
		err = s.audited(r, a.Account, auditNames[action], a.Customer, detail+by, func(ctx context.Context) error {
			// First in the history: once sent it may end before it is there, and
			// its result would be lost.
			s.record(r, set, tenant.Event{ID: e.ID, Customer: e.Customer, Account: e.Account, API: by != "", Kind: action, Service: sv.ID, Name: sv.Name, About: about, State: e.State})
			return s.Store.SendEntry(ctx, e)
		})
	}
	if err != nil {
		s.Logf("portal: %s (are the rights of deploy/mongo-portal.js up to date?): %v", action, err)
		return e, http.StatusServiceUnavailable, errEntries
	}
	return e, 0, nil
}

var auditNames = map[string]string{
	tenant.ActionRestart:  "client.restart",
	tenant.ActionBackup:   "client.backup",
	tenant.ActionRestore:  "client.restore",
	tenant.ActionDownload: "client.download",
	tenant.ActionExport:   "client.export",
	tenant.ActionLock:     "client.protect",
	tenant.ActionUnlock:   "client.unprotect",
}

const noService = "Ce service n'existe pas, ou n'est pas compris dans votre accès."

func (s *Server) serviceRestart(w http.ResponseWriter, r *http.Request, v *visit) {
	if v.view != nil {
		if sv, ok := v.view.Service(r.PathValue("id")); ok {
			page := "/services/" + url.PathEscape(sv.ID)
			if !v.access.Can(tenant.SecServices) {
				page = "/"
			}
			s.act(w, r, v, tenant.ActionRestart, sv, "", page)
			return
		}
	}
	s.render(w, r, http.StatusNotFound, "error", v, page{Title: "Page introuvable", Nav: "services", Data: noService})
}

// act leaves the action, then shows page.
func (s *Server) act(w http.ResponseWriter, r *http.Request, v *visit, action string, sv tenant.Service, backup, page string) {
	if (action == tenant.ActionRestart || action == tenant.ActionRestore) && r.PostFormValue("confirmation") != "oui" {
		s.redirect(w, r, v, page, &flash{Tone: "bad", Text: m("Cochez la case pour donner votre accord")})
		return
	}
	e, code, err := s.sendAction(r, v.set, v.access, action, sv, backup, "")
	if code != 0 {
		s.redirect(w, r, v, page, &flash{Tone: "bad", Text: m(err.Error())})
		return
	}
	s.waitEntry(r.Context(), e)
	s.redirect(w, r, v, page, nil)
}

// --- backups -------------------------------------------------------------------

type backupRow struct {
	tenant.Backup
	Open bool // it has a page: something can be done of it
}

// Page is its identifier in the address of its page.
func (b backupRow) Page() string { return cmp.Or(b.ID, b.Stored) }

type backupsOf struct {
	tenant.Service
	List   []backupRow
	More   bool // than List
	Make   bool // the button
	Export bool // its page
	Now    actionState
}

func (s *Server) backups(w http.ResponseWriter, r *http.Request, v *visit) {
	var out []backupsOf
	make, open := may(v.set, v.access, tenant.ActionBackup), may(v.set, v.access, tenant.ActionBackup) || may(v.set, v.access, tenant.ActionRestore) || may(v.set, v.access, tenant.ActionDownload)
	ask := v.set.BackupRequests && v.access.Owner
	var day []tenant.Entry
	if make || open {
		day = s.actionsOf(r.Context(), v.access.Customer)
	}
	for _, sv := range v.list() {
		b := backupsOf{Service: sv, Make: make && sv.CanAct(tenant.ActionBackup), More: len(sv.Backups.List) > backupsShown}
		sv.Backups.ShowLocks(v.view.At, day)
		b.Now = s.lastOf(day, sv, v.acc.ID, func(e tenant.Entry) bool { return e.Form != tenant.ActionRestart && may(v.set, v.access, e.Form) })
		b.Export = may(v.set, v.access, tenant.ActionExport) && sv.CanAct(tenant.ActionExport)
		b.Now.Page = "/sauvegardes?a=" + b.Now.At.Format("150405") + "#" + sv.ID
		for _, x := range sv.Backups.List[:min(len(sv.Backups.List), backupsShown)] {
			b.List = append(b.List, backupRow{x, open && x.ID != "" && sv.CanAct(tenant.ActionRestore) || ask && x.Stored != ""})
		}
		out = append(out, b)
	}
	s.render(w, r, http.StatusOK, "backups", v, page{Title: "Mes sauvegardes", Desc: "Ce qui est sauvegardé, depuis quand, et ce qui a échoué.", Nav: "backups", Data: out})
}

func (s *Server) backupMake(w http.ResponseWriter, r *http.Request, v *visit) {
	if v.view != nil {
		if sv, ok := v.view.Service(r.PathValue("id")); ok {
			page := "/"
			if v.access.Can(tenant.SecBackups) {
				page = "/sauvegardes#" + sv.ID
			}
			s.act(w, r, v, tenant.ActionBackup, sv, "", page)
			return
		}
	}
	s.render(w, r, http.StatusNotFound, "error", v, page{Title: "Page introuvable", Nav: "backups", Data: noService})
}

type backupData struct {
	Service           tenant.Service
	Backup            tenant.Backup
	Restore, Download bool
	Lock              bool // protect it, or not any more
	Ask               bool // kept elsewhere: the staff puts it back
	Now               actionState
}

// aBackup finds the backup of a page: nil when it is not theirs.
func aBackup(v *visit, r *http.Request) *backupData {
	if v.view == nil {
		return nil
	}
	sv, ok := v.view.Service(r.PathValue("id"))
	b, found := sv.Backup(r.PathValue("backup"))
	if ok && !found && v.set.BackupRequests && v.access.Owner {
		if b, found = sv.StoredBackup(r.PathValue("backup")); found {
			return &backupData{Service: sv, Backup: b, Ask: true}
		}
	}
	if !ok || !found {
		return nil
	}
	return &backupData{Service: sv, Backup: b, Restore: may(v.set, v.access, tenant.ActionRestore) && sv.CanAct(tenant.ActionRestore), Download: may(v.set, v.access, tenant.ActionDownload) && sv.CanAct(tenant.ActionDownload),
		Lock: may(v.set, v.access, tenant.ActionLock) && sv.CanAct(tenant.ActionLock)}
}

func (s *Server) backupPage(w http.ResponseWriter, r *http.Request, v *visit) {
	d := aBackup(v, r)
	if d == nil {
		s.noBackup(w, r, v)
		return
	}
	if d.Restore || d.Download || d.Lock {
		day := s.actionsOf(r.Context(), v.access.Customer)
		d.Service.Backups.ShowLocks(v.view.At, day)
		d.Backup, _ = d.Service.Backup(d.Backup.ID)
		d.Now = s.lastOf(day, d.Service, v.acc.ID, func(e tenant.Entry) bool {
			return e.Backup == d.Backup.ID && may(v.set, v.access, e.Form)
		})
	}
	d.Now.Page = r.URL.Path
	s.render(w, r, http.StatusOK, "backup", v, page{Title: d.Service.Name, Literal: true, Nav: "backups", Data: d})
}

func (s *Server) noBackup(w http.ResponseWriter, r *http.Request, v *visit) {
	s.render(w, r, http.StatusNotFound, "error", v, page{Title: "Page introuvable", Nav: "backups", Data: "Cette sauvegarde n'existe plus, ou n'est pas comprise dans votre accès."})
}

func (s *Server) backupAct(action string) func(http.ResponseWriter, *http.Request, *visit) {
	return func(w http.ResponseWriter, r *http.Request, v *visit) {
		d := aBackup(v, r)
		if d == nil || d.Ask {
			s.noBackup(w, r, v)
			return
		}
		page := "/"
		if v.access.Can(tenant.SecBackups) {
			page = "/sauvegardes/" + d.Service.ID + "/" + d.Backup.ID
		}
		s.act(w, r, v, action, d.Service, d.Backup.ID, page)
	}
}

// --- the whole server ----------------------------------------------------------

type exportData struct {
	Service tenant.Service
	Now     actionState // of the export
	Ready   bool        // it can be downloaded from this page
	Fetch   actionState // of its download
	Days    int
}

// exportOf finds what the page of an export shows: nil when it is not theirs.
// entry is the one that made the archive this account may download here. Later,
// or for someone else, it is one of the backups.
func (s *Server) exportOf(r *http.Request, v *visit) (d *exportData, entry string) {
	if v.view == nil || !may(v.set, v.access, tenant.ActionExport) {
		return nil, ""
	}
	sv, ok := v.view.Service(r.PathValue("id"))
	if !ok || !sv.CanAct(tenant.ActionExport) {
		return nil, ""
	}
	page := "/sauvegardes/" + sv.ID + "/export"
	d = &exportData{Service: sv, Days: tenant.ExportDays}
	day := s.actionsOf(r.Context(), v.access.Customer)
	for _, e := range day { // the newest first
		if e.Service != sv.ID || e.Form != tenant.ActionExport {
			continue
		}
		if e.Exported() && e.Account == v.acc.ID {
			entry, d.Ready = e.ID, true
			d.Fetch = s.lastOf(day, sv, v.acc.ID, func(x tenant.Entry) bool { return x.Form == tenant.ActionDownload && x.Backup == e.ID })
			d.Fetch.Page = page
		}
		break
	}
	d.Now = s.lastOf(day, sv, v.acc.ID, func(e tenant.Entry) bool { return e.Form == tenant.ActionExport })
	d.Now.Page = page
	return d, entry
}

func (s *Server) exportPage(w http.ResponseWriter, r *http.Request, v *visit) {
	d, _ := s.exportOf(r, v)
	if d == nil {
		s.render(w, r, http.StatusNotFound, "error", v, page{Title: "Page introuvable", Nav: "backups", Data: noService})
		return
	}
	s.render(w, r, http.StatusOK, "export", v, page{Title: d.Service.Name, Literal: true, Nav: "backups", Data: d})
}

func (s *Server) exportAct(w http.ResponseWriter, r *http.Request, v *visit) {
	if d, _ := s.exportOf(r, v); d != nil {
		s.act(w, r, v, tenant.ActionExport, d.Service, "", d.Now.Page)
		return
	}
	s.exportPage(w, r, v) // which says so
}

func (s *Server) exportFetch(w http.ResponseWriter, r *http.Request, v *visit) {
	d, entry := s.exportOf(r, v)
	if entry == "" {
		s.noBackup(w, r, v)
		return
	}
	s.act(w, r, v, tenant.ActionDownload, d.Service, entry, d.Now.Page)
}
