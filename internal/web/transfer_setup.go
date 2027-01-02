package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/transfer"
)

// What a transfer carries besides the files: the startup variables, the
// schedules, then the link with the service.

// setupChoice is one thing a person may carry, by its name: a value may be
// a password.
type setupChoice struct {
	Name    string
	Checked bool
}

type setupPlan struct {
	Can       bool // both panels gave their setup
	Variables []setupChoice
	Locked    []string // they differ, only the administration of the panel changes them
	Schedules []string
	Carry     bool   // the schedules
	Problem   string // why it cannot be read
	Databases []databaseChoice
}

func undoContext(id string) string { return "transfer-undo:" + id }

// setupPlan compares the two servers. posted is nil when the form opens.
func (s *Server) setupPlan(ctx context.Context, src, dst core.Place, posted url.Values) setupPlan {
	var p setupPlan
	from, ok := src.(core.Tuned)
	to, ok2 := dst.(core.Tuner)
	if !ok || !ok2 || s.AccountBox == nil {
		return p
	}
	a, err := from.Setup(ctx)
	if err == nil {
		var b core.Setup
		if b, err = to.Setup(ctx); err == nil {
			var differ []string
			differ, p.Locked = transfer.Differ(a, b)
			for _, key := range differ {
				checked := !transfer.Own(key)
				if posted != nil {
					checked = slices.Contains(posted["variable"], key)
				}
				p.Variables = append(p.Variables, setupChoice{key, checked})
			}
		}
	}
	if err != nil {
		p.Problem = transferError(err)
		return p
	}
	p.Can = true
	for _, x := range a.Schedules {
		p.Schedules = append(p.Schedules, x.Name)
	}
	p.Carry = len(p.Schedules) > 0 && (posted == nil || posted.Get("schedules") == "1")
	return p
}

func (p setupPlan) into(t *store.Transfer) {
	for _, v := range p.Variables {
		if v.Checked {
			t.Variables = append(t.Variables, v.Name)
		}
	}
	t.Schedules = p.Carry
	for _, d := range p.Databases {
		if d.Checked {
			t.Databases = append(t.Databases, d.Name)
		}
	}
}

// errOnlyFiles: an archive and an SFTP account have no settings to give.
var errOnlyFiles = errors.New("cette source n'a que des fichiers")

func (o outsideSource) Setup(ctx context.Context) (core.Setup, error) {
	x, ok := o.Source.(core.Tuned)
	if !ok {
		return core.Setup{}, errOnlyFiles
	}
	out, err := x.Setup(ctx)
	return out, outsideError(err)
}

func (m *moving) undo() (u transfer.Undo, err error) {
	if m.t.Undo == "" {
		return u, nil
	}
	if m.s.AccountBox == nil {
		return u, errors.New("la clé de chiffrement de Cairn n'est plus là")
	}
	raw, err := m.s.AccountBox.Open(m.t.Undo, undoContext(m.t.ID))
	if err != nil {
		return u, err
	}
	return u, json.Unmarshal([]byte(raw), &u)
}

func (m *moving) keepUndo(ctx context.Context, u transfer.Undo) error {
	if m.s.AccountBox == nil {
		return errors.New("la clé de chiffrement de Cairn n'est plus là")
	}
	raw, err := json.Marshal(u)
	if err != nil {
		return err
	}
	if m.t.Undo, err = m.s.AccountBox.Seal(string(raw), undoContext(m.t.ID)); err != nil {
		return err
	}
	return m.save(ctx)
}

func (m *moving) tuner() (core.Tuner, error) {
	to, ok := m.dst.(core.Tuner)
	if !ok {
		return nil, errors.New("Cairn ne sait pas changer les réglages de ce serveur")
	}
	return to, nil
}

func (m *moving) left(list []transfer.Left) {
	m.t.Left = nil
	for _, l := range list {
		m.t.Left = append(m.t.Left, store.TransferLeft(l))
	}
}

// copySetup carries the choices. What a panel refuses is told, and does not
// stop a copy whose files are good.
func (m *moving) copySetup(ctx context.Context, p *jobs.Progress) error {
	from, ok := m.src.(core.Tuned)
	if !ok {
		return errors.New("Cairn ne sait pas lire les réglages du serveur de départ")
	}
	to, err := m.tuner()
	if err != nil {
		return err
	}
	src, err := from.Setup(ctx)
	if errors.Is(err, errOnlyFiles) {
		p.Note("Rien à reprendre : cette source n'a que des fichiers")
		return nil
	}
	if err != nil {
		return err
	}
	u, err := m.undo()
	if err != nil {
		return err
	}
	want := transfer.Choice{Variables: m.t.Variables, Every: m.t.EveryVariable, Schedules: m.t.Schedules}
	if n := len(src.Schedules); want.Schedules && n > 2 {
		p.Note(fmt.Sprintf("Le panel ne crée souvent que deux tâches planifiées par minute : environ %d minute(s) pour %d tâches", (n-1)/2, n))
	}
	did, left, err := transfer.CopySetup(ctx, src, to, want, &u, func() error { return m.keepUndo(ctx, u) })
	if err != nil {
		return err
	}
	m.left(left)
	p.Note(fmt.Sprintf("%d variable(s) et %d tâche(s) planifiée(s) reprises, %d à refaire à la main", did.Variables, did.Schedules, len(left)))
	return m.save(ctx)
}

func (m *moving) putSetupBack(ctx context.Context, p *jobs.Progress) error {
	u, err := m.undo()
	if err != nil {
		return err
	}
	if !u.Ready {
		p.Note("Rien n'avait été copié")
		return nil
	}
	to, err := m.tuner()
	if err != nil {
		return err
	}
	left, err := transfer.PutBack(ctx, to, u)
	if err != nil {
		return err
	}
	m.left(left)
	if len(left) > 0 {
		p.Note(fmt.Sprintf("%d réglage(s) à remettre à la main", len(left)))
	}
	return m.save(ctx)
}

// startSchedules runs when the copy is kept, not before.
func (m *moving) startSchedules(ctx context.Context) error {
	u, err := m.undo()
	if err != nil || len(u.Made) == 0 {
		return err
	}
	inv, _, err := m.s.loadInventory(ctx)
	if err != nil {
		return err
	}
	if m.dst, err = m.s.target(ctx, inv, m.t); err != nil {
		return err
	}
	to, err := m.tuner()
	if err != nil {
		return err
	}
	left, err := transfer.StartSchedules(ctx, to, u)
	for _, l := range left {
		m.t.Left = append(m.t.Left, store.TransferLeft(l))
	}
	return err
}

// --- the service that was on the source ----------------------------------------------

type transferLink struct{ Ref, Name string }

// linkAfter offers to tie the service to the server that replaces the old
// one. nil: nothing to do, or not for this person.
func (s *Server) linkAfter(ix *index, t store.Transfer, request string) *transferLink {
	if ix == nil || t.State != store.TransferAccepted {
		return nil
	}
	ref := request
	if l, ok := ix.linkSrv[t.From]; ref == "" && ok && l.Safe() {
		ref = l.Service.String()
	}
	sv, ok := ix.services[ref]
	if !ok || !slices.ContainsFunc(s.linkOptions(ix, sv), func(o option) bool { return o.Value == t.To && !o.Selected }) {
		return nil
	}
	if l, ok := ix.linkSvc[ref]; ok && l.Safe() && l.Server.String() == t.To {
		return nil
	}
	return &transferLink{ref, firstNonEmpty(sv.Name, ref)}
}

// askedService is the one a customer wanted the server for.
func (s *Server) askedService(ctx context.Context, t store.Transfer) string {
	ts, ok := s.portalStore()
	if !ok || t.Request == "" {
		return ""
	}
	q, err := ts.ClientRequest(ctx, t.Request)
	if err != nil {
		return ""
	}
	return q.Service
}

func (s *Server) transferLinkSave(w http.ResponseWriter, r *http.Request) {
	row, ok := s.findTransfer(w, r)
	if !ok {
		return
	}
	ix, _ := s.load(w, r)
	if ix == nil {
		return
	}
	l := s.linkAfter(ix, row.Transfer, s.askedService(r.Context(), row.Transfer))
	if l == nil || l.Ref != r.PostFormValue("service") {
		s.settingsRefused(w, r, "Ce serveur n'existe plus, ou il est déjà lié à un autre service.", transferURL(row.ID))
		return
	}
	s.changeSetting(w, r, "settings.link", l.Ref, "serveur "+strconv.Quote(row.To), "Lien enregistré.", transferURL(row.ID), true, func(ctx context.Context, actor string) error {
		return s.Settings.SaveLink(ctx, l.Ref, row.To, actor)
	})
}

// remainingLabel is "" while the time left cannot be told.
func remainingLabel(st store.JobStep) string {
	d, ok := st.Remaining(time.Now())
	switch d = d.Round(time.Minute); {
	case !ok:
		return ""
	case d < time.Minute:
		return "Encore moins d'une minute"
	case d < time.Hour:
		return fmt.Sprintf("Encore environ %d min", int(d.Minutes()))
	}
	return fmt.Sprintf("Encore environ %d h %d min", int(d.Hours()), int(d.Minutes())%60)
}
