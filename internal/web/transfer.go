package web

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/action"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/transfer"
)

// A server copied over another one: package transfer does the work, in a
// long operation; here a person chooses, confirms, then decides.

const (
	transfersPath  = "/infra/transferts"
	transfersShown = 100
	jobCopy        = "transfer.copy"
	jobReturn      = "transfer.return"
	// transferStep is for one step: hundreds of gigabytes take hours.
	transferStep = 24 * time.Hour
)

func transferURL(id string) string { return transfersPath + "/" + url.PathEscape(id) }

func (s *Server) transferRoutes(mux *http.ServeMux) {
	const p = store.PermInfra
	mux.HandleFunc("GET "+transfersPath, s.space(p, s.transfersPage))
	if _, ok := s.Store.(store.TransferStore); !ok || s.Jobs == nil {
		return
	}
	mux.HandleFunc("GET "+transfersPath+"/nouveau", s.writer(p, s.transferNew))
	mux.HandleFunc("POST "+transfersPath+"/nouveau", s.writer(p, s.transferStart))
	mux.HandleFunc("GET "+buildPath, s.writer(p, s.buildNew))
	mux.HandleFunc("POST "+buildPath, s.writer(p, s.buildStart))
	if s.canImport() {
		mux.HandleFunc("GET "+importPath, s.writer(p, s.importNew))
		mux.HandleFunc("POST "+importPath, s.writer(p, s.importStart))
		mux.HandleFunc("POST "+transfersPath+"/demandes/{id}/refuser", s.writer(p, s.requestRefuse))
	}
	s.exportRoutes(mux)
	mux.HandleFunc("GET "+transfersPath+"/{id}", s.space(p, s.transferPage))
	mux.HandleFunc("POST "+transfersPath+"/{id}/garder", s.writer(p, s.transferAccept))
	mux.HandleFunc("POST "+transfersPath+"/{id}/relier", s.writer(p, s.transferLinkSave))
	mux.HandleFunc("GET "+transfersPath+"/domaines/{id}", s.writer(p, s.dnsPage))
	mux.HandleFunc("POST "+transfersPath+"/{id}/domaines", s.writer(p, s.dnsChange))
	mux.HandleFunc("POST "+transfersPath+"/{id}/domaines/remettre", s.writer(p, s.dnsBack))
	mux.HandleFunc("POST "+transfersPath+"/{id}/revenir", s.writer(p, s.transferReturn))
}

func (s *Server) transferStore() store.TransferStore {
	ts, _ := s.Store.(store.TransferStore)
	return ts
}

var errNotMovable = errors.New("Cairn ne sait pas copier les serveurs de cette source")

// place finds the files of a server, now.
func (s *Server) place(ctx context.Context, inv *core.Inventory, ref string) (core.Place, error) {
	if s.Operator == nil {
		return nil, errNoOperator
	}
	i := slices.IndexFunc(inv.Servers, func(x core.Server) bool { return x.Ref.String() == ref })
	if i < 0 {
		return nil, errors.New(missingText(inv, ref))
	}
	srv := inv.Servers[i]
	m, ok := s.mover(srv.Ref)
	if !ok {
		return nil, errNotMovable
	}
	// Read again: its node may have changed since the inventory.
	if rd, ok := m.(core.ServerReader); ok {
		var err error
		if srv, err = rd.Server(ctx, srv.Ref.ID); err != nil {
			return nil, err
		}
	}
	return m.Place(ctx, srv)
}

// vault finds the backups the system of a server keeps of it.
func (s *Server) vault(ctx context.Context, inv *core.Inventory, ref string) (core.Vault, error) {
	i := slices.IndexFunc(inv.Servers, func(x core.Server) bool { return x.Ref.String() == ref })
	if i < 0 || inv.Servers[i].Ref.System != core.SystemExtension {
		return s.place(ctx, inv, ref)
	}
	if s.Running == nil {
		return nil, extension.ErrNotRunning
	}
	return s.Running.Vault(inv.Servers[i].Ref), nil
}

// adapter also finds the extensions that act on what they bring.
func (s *Server) adapter(name string) (any, bool) {
	if id, ok := strings.CutPrefix(name, action.ExtensionName("")); ok {
		if s.Running == nil {
			return nil, false
		}
		if strings.HasSuffix(id, core.ExtensionBilling) {
			return s.Running.Billing(id)
		}
		return s.Running.Power(id), true
	}
	return s.Operator.Adapter(name)
}

func (s *Server) mover(ref core.SourceRef) (core.Mover, bool) {
	if s.Operator == nil {
		return nil, false
	}
	if ref.System == core.SystemExtension {
		if s.Running == nil {
			return nil, false
		}
		return s.Running.Files(ref.Instance)
	}
	a, _ := s.Operator.Adapter(ref.Instance)
	m, ok := a.(core.Mover)
	return m, ok
}

// --- the operations ---------------------------------------------------------------------

func (s *Server) registerTransfers() {
	s.Jobs.Register(jobs.Kind{Name: jobCopy, Label: "Copie d'un serveur", Perm: store.PermInfra, Pool: poolCopy, Uses: s.usesTransfer, Plan: s.planCopy})
	s.Jobs.Register(jobs.Kind{Name: jobReturn, Label: "Retour en arrière d'un transfert", Perm: store.PermInfra, Pool: poolCopy, Priority: 10, Uses: s.usesTransfer, Plan: s.planReturn})
	s.Jobs.Register(jobs.Kind{Name: jobExpire, Label: "Suppression d'une archive à sa date", Perm: store.PermInfra, Pool: poolCopy, AutoResume: true, Uses: s.usesExport, Plan: s.planExpire})
	s.Jobs.Register(jobs.Kind{Name: jobExport, Label: "Export d'un serveur", Perm: store.PermInfra, Pool: poolCopy, Uses: s.usesExport, Plan: s.planExport})
}

// usesTransfer and usesExport name the servers of an operation: nothing else
// acts on them until it ends.
func (s *Server) usesTransfer(ctx context.Context, j store.Job) ([]string, error) {
	t, err := s.transferStore().Transfer(ctx, j.Subject)
	if err != nil || t.Outside {
		return []string{t.To}, err
	}
	return []string{t.From, t.To}, nil
}

func (s *Server) usesExport(ctx context.Context, j store.Job) ([]string, error) {
	e, err := s.transferStore().Export(ctx, j.Subject)
	return []string{e.Server}, err
}

// moving is a transfer under way, shared by the steps of one run.
type moving struct {
	s    *Server
	t    store.Transfer
	src  core.Source
	dst  core.Place
	want transfer.Contents // of the source, read once, without what is skipped
	// The same two under the speed limit, to read and send files.
	slowSrc core.Source
	slowDst core.Place
	limit   *transfer.Limiter
	again   bool // an earlier run began the copy
}

func (m *moving) skip() transfer.Skip { return transfer.Skip(m.t.Skip) }

func (m *moving) report() *store.TransferReport {
	if m.t.Report == nil {
		m.t.Report = &store.TransferReport{StartedAt: m.s.Now().UTC()}
	}
	return m.t.Report
}

func (s *Server) moving(ctx context.Context, j store.Job, state string) (*moving, error) {
	t, err := s.transferStore().Transfer(ctx, j.Subject)
	if err != nil {
		return nil, err
	}
	if t.State != state {
		return nil, errors.New("ce transfert a changé entre-temps")
	}
	inv, _, err := s.loadInventory(ctx)
	if err != nil {
		return nil, err
	}
	m := &moving{s: s, t: t}
	if m.dst, err = s.target(ctx, inv, t); err != nil {
		return nil, fmt.Errorf("serveur de destination : %w", err)
	}
	if m.src, err = s.source(ctx, inv, t); err != nil && state == store.TransferCopying {
		return nil, fmt.Errorf("serveur de départ : %w", err)
	}
	limit := transfer.NewLimiter(int64(t.Rate) * mega)
	m.limit = limit
	m.slowDst = limit.Place(m.dst)
	if m.src != nil {
		m.slowSrc = limit.Source(m.src)
	}
	return m, nil
}

// target finds where it goes. One Cairn just made is not in the inventory.
func (s *Server) target(ctx context.Context, inv *core.Inventory, t store.Transfer) (core.Place, error) {
	if !t.Built || slices.ContainsFunc(inv.Servers, func(x core.Server) bool { return x.Ref.String() == t.To }) {
		return s.place(ctx, inv, t.To)
	}
	i := slices.IndexFunc(inv.Servers, func(x core.Server) bool { return x.Ref.String() == t.From })
	if i < 0 {
		return nil, errors.New(missingText(inv, t.From))
	}
	b, ok := s.builder(inv.Servers[i].Ref) // both are on the same panel
	if !ok {
		return nil, errNoOperator
	}
	srv, err := b.Server(ctx, t.To[strings.LastIndex(t.To, ":")+1:])
	if err != nil {
		return nil, err
	}
	return b.Place(ctx, srv)
}

// source finds what is copied: nil with an error.
func (s *Server) source(ctx context.Context, inv *core.Inventory, t store.Transfer) (core.Source, error) {
	if t.Outside {
		return s.outside(t)
	}
	p, err := s.place(ctx, inv, t.From)
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (m *moving) save(ctx context.Context) error {
	// What was just made on a panel must not be forgotten.
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	t, err := m.s.transferStore().SaveTransfer(c, m.t)
	if err == nil {
		m.t = t
	}
	return err
}

// step wraps what every step does with its errors.
func (m *moving) step(j store.Job, key, label string, fn func(ctx context.Context, p *jobs.Progress) error) jobs.Step {
	return jobs.Step{Key: key, Label: label, Required: true, Alone: true, Timeout: transferStep, Run: func(ctx context.Context, p *jobs.Progress) error {
		err := fn(ctx, p)
		if err != nil && ctx.Err() == nil {
			err = errors.New(transferError(err))
			m.s.Alerts.ActionFailed(ctx, j.By, j.Kind, m.t.To, err.Error())
		}
		return err
	}}
}

const tooOftenFR = "Le panel refuse d'en faire autant à la suite (souvent deux sauvegardes par serveur toutes les dix minutes) : attends un peu, puis reprends."

// transferError explains what a panel answers, and leaves our own sentences.
func transferError(err error) string {
	var se *httpx.StatusError
	switch {
	case errors.Is(err, httpx.ErrNotPublic):
		return "Cette adresse mène à un réseau privé : seul Internet est permis ici."
	case !errors.As(err, &se):
		return err.Error()
	case se.Code == http.StatusTooManyRequests:
		return tooOftenFR
	case se.Code == http.StatusUnauthorized, se.Code == http.StatusForbidden, se.Code == http.StatusNotFound, se.Code == http.StatusConflict:
		return restartErrorFR(err)
	}
	return "Le panel ou le node a refusé : " + truncateRunes(err.Error(), 300)
}

func (m *moving) states(ctx context.Context) (src, dst core.PlaceState, err error) {
	if src, err = m.src.State(ctx); err != nil {
		return src, dst, err
	}
	dst, err = m.dst.State(ctx)
	return src, dst, err
}

const mega = 1 << 20

var errNoClear = errors.New("Cairn ne sait pas supprimer de fichiers sur le serveur de destination")

// sizeKnown: a panel keeps the size it saw last, which for a stopped server may
// be the one of right after its installation. So little is not a server.
func sizeKnown(st core.PlaceState) bool { return st.DiskUsed >= mega }

// topShown is how many names of what is already at the target are told.
const topShown = 8

// there lists what the target holds before a copy, nil when it is empty or
// when its system does not say.
type there struct {
	Known bool // false: nobody could look
	Names []string
	More  int
	Can   bool // it can be cleared first
}

func whatIsThere(ctx context.Context, dst core.Place) (t there) {
	_, t.Can = dst.(core.PathRemover)
	l, ok := dst.(core.Lister)
	if !ok {
		return t
	}
	names, err := l.TopNames(ctx)
	if err != nil {
		return t
	}
	slices.Sort(names)
	t.Known, t.Names = true, names
	if len(names) > topShown {
		t.Names, t.More = names[:topShown], len(names)-topShown
	}
	return t
}

func (m *moving) wanted(ctx context.Context) (err error) {
	if m.want == nil {
		if m.want, err = transfer.Read(ctx, m.slowSrc, m.t.Copy, nil); err != nil {
			m.want = nil
			return err
		}
		rep := m.report()
		rep.Skipped, rep.SkippedBytes = m.skip().Without(m.want)
		rep.Files, rep.Bytes = len(m.want), m.want.Bytes()
		if len(m.want) == 0 {
			err = errors.New("il n'y a aucun fichier à copier")
		}
	}
	return err
}

func (s *Server) planCopy(ctx context.Context, j store.Job) ([]jobs.Step, error) {
	m, err := s.moving(ctx, j, store.TransferCopying)
	if err != nil {
		return nil, err
	}
	var steps []jobs.Step
	if m.t.Built {
		steps = append(steps, m.step(j, "install", "Attendre l'installation du nouveau serveur", m.installed))
	}
	steps = append(steps,
		m.step(j, "check", "Vérifier les deux serveurs", func(ctx context.Context, p *jobs.Progress) error {
			src, dst, err := m.states(ctx)
			if err != nil {
				return err
			}
			m.again = m.t.Report != nil
			rep := m.report()
			rep.Databases = src.Databases
			if m.t.Postgres != nil {
				rep.Databases++ // no panel counts it
			}
			if n := src.Databases - len(m.t.Databases); n > 0 {
				if sizeKnown(src) {
					p.Note(fmt.Sprintf("%s, et %d base(s) de données à copier toi-même", transfer.Size(src.DiskUsed), n))
				} else {
					p.Note(fmt.Sprintf("%d base(s) de données à copier toi-même", n))
				}
			} else if sizeKnown(src) { // else only known once read
				p.Note(transfer.Size(src.DiskUsed))
			}
			if err := transfer.Check(src, dst, m.t.Copy != "", m.t.Before != ""); err != nil {
				return err
			}
			m.tellStart(ctx, src)
			return nil
		}),
		m.step(j, "source", "Sauvegarder le serveur de départ", func(ctx context.Context, p *jobs.Progress) error {
			if o, ok := m.src.(outsideSource); ok && transfer.ReadAsIs(o.Source) {
				p.Note("Lu tel quel : aucune sauvegarde n'est possible là-bas")
			}
			return m.snapshot(ctx, m.src, &m.t.Copy, "Cairn : copie")
		}),
		m.step(j, "before", "Sauvegarder le serveur de destination", func(ctx context.Context, p *jobs.Progress) error {
			if m.t.Writing {
				return nil // what is there now is no longer what was there before
			}
			if err := m.refreshBefore(ctx); err != nil {
				return err
			}
			old := m.t.Before
			if err := m.snapshot(ctx, m.dst, &m.t.Before, "Cairn : avant la copie"); err != nil || m.t.Before == old {
				return err
			}
			now := m.s.Now().UTC()
			m.t.BeforeAt = &now
			return m.save(ctx)
		}),
		m.step(j, "copy", "Copier les fichiers (Mo)", m.copy),
	)
	if m.t.Setup() {
		steps = append(steps, m.step(j, "setup", "Reprendre les réglages du serveur", m.copySetup))
	}
	if len(m.t.Databases) > 0 {
		steps = append(steps, m.step(j, "databases", "Copier les bases de données (lignes)", m.copyDatabases))
	}
	if m.t.Postgres != nil {
		steps = append(steps, m.step(j, "postgres", "Copier la base PostgreSQL (lignes)", m.copyPostgres))
	}
	return append(steps, m.step(j, "verify", "Comparer chaque fichier", m.verify)), nil
}

// beforeAge: a copy started again later than that saves the target anew.
const beforeAge = 10 * time.Minute

// refreshBefore forgets the save of the target when nothing was written since
// and it is not fresh: its owner may have used the server in the meantime, and
// going back must not undo that.
func (m *moving) refreshBefore(ctx context.Context) error {
	if m.t.Before == "" || m.t.BeforeAt != nil && m.s.Now().Sub(*m.t.BeforeAt) < beforeAge {
		return nil
	}
	if err := m.dst.DeleteSnapshot(ctx, m.t.Before); err != nil {
		return err // nothing is lost, and there may be no room for another one
	}
	m.t.Before, m.t.BeforeAt = "", nil
	return m.save(ctx)
}

// stray remembers a snapshot to delete at the end.
func (m *moving) stray(id string, target bool) {
	m.t.Strays = append(m.t.Strays, store.TransferStray{ID: id, Target: target})
}

// snapshot makes one, unless an earlier run already did.
func (m *moving) snapshot(ctx context.Context, p core.Source, id *string, name string) error {
	if *id != "" {
		ok, err := p.HasSnapshot(ctx, *id)
		if err != nil || ok {
			return err
		}
	}
	got, err := p.Snapshot(ctx, name+" "+m.t.ID[:6])
	if err != nil {
		if got != "" { // the panel may still end it
			m.stray(got, p == core.Source(m.dst))
			err = errors.Join(err, m.save(context.WithoutCancel(ctx)))
		}
		return err
	}
	*id = got
	return m.save(ctx)
}

func (m *moving) copy(ctx context.Context, p *jobs.Progress) error {
	src, dst, err := m.states(ctx)
	if err != nil {
		return err
	}
	if err := transfer.Check(src, dst, true, true); err != nil {
		return err
	}
	if ok, err := m.dst.HasSnapshot(ctx, m.t.Before); err != nil {
		return err
	} else if !ok {
		return errors.New("la sauvegarde du serveur de destination a disparu : sans elle, impossible de revenir en arrière")
	}
	if err := transfer.Workspace(os.TempDir(), pieceOf(dst)); err != nil {
		return err
	}
	if err := m.wanted(ctx); err != nil {
		return err
	}
	have, err := transfer.Read(ctx, m.slowDst, m.t.Before, nil)
	if err != nil {
		return err
	}
	var old []string
	if m.t.Clear {
		old, m.report().Removed = transfer.Stale(m.want, have, m.skip())
	}
	if err := transfer.Room(m.want, have, dst); err != nil {
		return err
	}
	resumed := m.t.Writing
	m.t.Writing = true
	if err := m.save(ctx); err != nil {
		return err
	}
	if len(old) > 0 {
		r, ok := m.dst.(core.PathRemover)
		if !ok {
			return errNoClear
		}
		if err := transfer.Clear(ctx, r, old); err != nil {
			return err
		}
	}
	var early transfer.Copied
	if resumed {
		// What an earlier run sent is counted with the rest.
		now := m.halfway(ctx)
		for name, f := range m.want {
			if now[name] == f && have[name] != f {
				early.Sent++
				early.Bytes += f.Size
			}
		}
		have = now
	}
	total := int((m.want.Bytes() + mega - 1) / mega)
	news := m.news(ctx, m.want.Bytes())
	did, err := transfer.Copy(ctx, m.slowSrc, m.t.Copy, m.slowDst, m.want, have, m.skip(), dst.MaxPiece, os.TempDir(), func(n int64) {
		p.Set(int(n/mega), total)
		news.at(n)
	})
	news.wait()
	did.Sent, did.Bytes, did.Same = did.Sent+early.Sent, did.Bytes+early.Bytes, max(did.Same-early.Sent, 0)
	rep := m.report()
	rep.Sent, rep.SentBytes, rep.Special = did.Sent, did.Bytes, did.Skipped
	if err == nil {
		err = m.save(ctx)
	}
	if rep.Removed > 0 {
		p.Note(fmt.Sprintf("%d ancien(s) fichier(s) retiré(s), %d envoyé(s), %d déjà identique(s)", rep.Removed, did.Sent, did.Same))
	} else {
		p.Note(fmt.Sprintf("%d fichier(s) envoyé(s), %d déjà identique(s)", did.Sent, did.Same))
	}
	return err
}

// bigCopy: above it, reading what a copy cut halfway already wrote costs less
// than sending everything again.
var bigCopy int64 = 5 << 30

// halfway is what the target holds after a copy that was cut. Nil when it is
// not known: everything is sent again.
func (m *moving) halfway(ctx context.Context) transfer.Contents {
	if m.want.Bytes() < bigCopy {
		return nil // a panel makes few backups in ten minutes, the check needs one
	}
	got, err := m.arrived(ctx)
	if err != nil {
		m.s.Logf("web: transfert %s : tout est renvoyé : %v", m.t.ID, err)
		return nil
	}
	return got
}

// verify compares, and sends once more what arrived different.
func (m *moving) verify(ctx context.Context, p *jobs.Progress) error {
	for again := false; ; again = true {
		got, err := m.arrived(ctx)
		if err != nil {
			return err
		}
		wrong, extra := transfer.Diff(m.want, got)
		if len(wrong) == 0 && m.t.Clear {
			if old, n := transfer.Stale(m.want, got, m.skip()); n > 0 {
				return fmt.Errorf("%d ancien(s) fichier(s) toujours à l'arrivée, dont %s", n, old[0])
			}
		}
		if len(wrong) == 0 {
			p.Note(fmt.Sprintf("%d fichier(s) identique(s), %d autre(s) déjà là et gardé(s)", len(m.want), extra))
			now, rep := m.s.Now().UTC(), m.report()
			rep.CheckedAt, rep.Kept = &now, extra
			m.t.State = store.TransferReady
			if err := m.save(ctx); err != nil {
				return err
			}
			m.s.Alerts.TransferReady(ctx, m.t.FromName, m.t.ToName, m.t.By, m.did(), len(m.t.Left))
			return nil
		}
		if again {
			return fmt.Errorf("%d fichier(s) différent(s) ou manquant(s) à l'arrivée, dont %s", len(wrong), strings.Join(wrong[:min(3, len(wrong))], ", "))
		}
		src, dst, err := m.states(ctx)
		if err != nil {
			return err
		}
		if err := transfer.Check(src, dst, true, true); err != nil {
			return err
		}
		m.report().Again = len(wrong)
		if _, err := transfer.Copy(ctx, m.slowSrc, m.t.Copy, m.slowDst, m.want, got, m.skip(), dst.MaxPiece, os.TempDir(), nil); err != nil {
			return err
		}
	}
}

// arrived reads what the target holds now.
func (m *moving) arrived(ctx context.Context) (transfer.Contents, error) {
	// One left by an earlier run is older than what was sent since.
	if m.t.Check != "" {
		m.dropCheck(ctx)
	}
	if err := m.snapshot(ctx, m.dst, &m.t.Check, "Cairn : contrôle"); err != nil {
		return nil, err
	}
	defer m.dropCheck(ctx)
	if err := m.wanted(ctx); err != nil {
		return nil, err
	}
	return transfer.Read(ctx, m.slowDst, m.t.Check, nil)
}

func (m *moving) dropCheck(ctx context.Context) {
	if err := m.dst.DeleteSnapshot(context.WithoutCancel(ctx), m.t.Check); err != nil {
		m.s.Logf("web: transfert %s : sauvegarde de contrôle non supprimée : %v", m.t.ID, err)
		m.stray(m.t.Check, true)
	}
	m.t.Check = ""
	if err := m.save(ctx); err != nil {
		m.s.Logf("web: transfert %s : %v", m.t.ID, err)
	}
}

// pieceOf is the archive sent at once, but for a file that is bigger alone.
func pieceOf(dst core.PlaceState) int64 {
	if dst.MaxPiece == 0 {
		return transfer.UsualPiece
	}
	return min(dst.MaxPiece, transfer.UsualPiece)
}

func (s *Server) planReturn(ctx context.Context, j store.Job) ([]jobs.Step, error) {
	m, err := s.moving(ctx, j, store.TransferReturning)
	if err != nil {
		return nil, err
	}
	steps := []jobs.Step{
		m.step(j, "restore", "Remettre le serveur de destination comme avant", func(ctx context.Context, p *jobs.Progress) error {
			if !m.t.Writing {
				p.Note("Rien n'avait été copié")
				return nil
			}
			st, err := m.dst.State(ctx)
			if err != nil {
				return err
			}
			if st.Busy {
				return transfer.ErrBusy
			}
			if st.Power != "offline" {
				return transfer.ErrRunning
			}
			err = m.dst.RestoreSnapshot(ctx, m.t.Before)
			if errors.Is(err, core.ErrUnconfirmed) {
				p.Note("Le panel ne dit pas si la restauration a réussi : regarde les fichiers du serveur")
				return nil
			}
			return err
		}),
	}
	if m.t.Setup() {
		steps = append(steps, m.step(j, "setup", "Remettre ses réglages comme avant", m.putSetupBack))
	}
	if len(m.t.Databases) > 0 {
		steps = append(steps, m.step(j, "databases", "Supprimer les bases de données créées par la copie", m.dropDatabases))
	}
	return append(steps,
		m.step(j, "end", "Terminer", func(ctx context.Context, _ *jobs.Progress) error {
			m.forget(ctx)
			m.keptPostgres()
			s.settleRequest(ctx, m.t, tenant.RequestFailed)
			m.t.State = store.TransferReturned
			if err := m.save(ctx); err != nil {
				return err
			}
			s.Alerts.Progress(ctx, "retour en arrière terminé", []string{"Serveur : " + m.t.ToName, "Par : " + m.t.DecidedBy}, true)
			return nil
		})), nil
}

// forget deletes the snapshots that served to copy. The one of the target,
// from before, stays: people may still want it.
func (m *moving) forget(ctx context.Context) {
	for _, x := range []struct {
		p  core.Source
		id *string
	}{{m.src, &m.t.Copy}, {m.dst, &m.t.Check}} {
		if x.p == nil || *x.id == "" {
			continue
		}
		if err := x.p.DeleteSnapshot(ctx, *x.id); err != nil {
			m.s.Logf("web: transfert %s : sauvegarde de travail non supprimée : %v", m.t.ID, err)
			continue
		}
		*x.id = ""
	}
	m.t.Strays = slices.DeleteFunc(slices.Clone(m.t.Strays), func(x store.TransferStray) bool {
		p := m.src
		if x.Target {
			p = m.dst
		}
		if p == nil {
			return false
		}
		err := p.DeleteSnapshot(ctx, x.ID)
		if err != nil {
			m.s.Logf("web: transfert %s : sauvegarde de travail non supprimée : %v", m.t.ID, err)
		}
		return err == nil
	})
	m.t.Undo = ""
	m.t.Access = "" // even when a snapshot stays at the other provider
}

// --- pages ------------------------------------------------------------------------------

type transferRow struct {
	store.Transfer
	Job *jobRow
}

// Stopped: the copy ended without its result.
func (r transferRow) Stopped() bool {
	return (r.State == store.TransferCopying || r.State == store.TransferReturning) && (r.Job == nil || !r.Job.Open())
}

func (r transferRow) CanReturn() bool {
	return r.State == store.TransferReady || r.Stopped()
}

func (s *Server) transfersPage(w http.ResponseWriter, r *http.Request) {
	d := struct {
		Able, Import bool
		List         []store.Transfer
		Requests     []requestRow
		Exports      []store.Export
	}{Able: s.transferStore() != nil && s.Jobs != nil && s.Operator != nil, Import: s.canImport()}
	if ts := s.transferStore(); ts != nil {
		var err error
		if d.List, err = ts.Transfers(r.Context(), transfersShown); err == nil {
			d.Exports, err = ts.Exports(r.Context(), transfersShown)
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
	}
	inv, snap, _ := s.loadInventory(r.Context())
	var err error
	if d.Requests, err = s.waitingRequests(r.Context(), inv); err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "transfers", view{Title: "Transferts", Nav: "transfers", Snapshot: snap, Data: d})
}

type transferForm struct {
	From, To []option
	BuildURL string // to copy into a server that does not exist yet
	Import   bool   // a server of another provider can be copied too
	Plan     bool   // both are chosen
	FromRef  string
	ToRef    string
	FromName string
	ToName   string
	Confirm  string // what to type
	Source   core.PlaceState
	Target   core.PlaceState
	Setup    setupPlan
	There    there // at the target, before the copy
	Options  copyOptions
	Postgres postgresForm
	Problem  string // the plan cannot work
	Refused  string // it can, but what was sent was not accepted
}

func serverLabel(x core.Server) string {
	return firstNonEmpty(x.Name, x.Ref.ID) + " · " + x.Ref.Instance + " n° " + x.Ref.ID
}

// movable lists the servers Cairn can copy, or copy over.
func (s *Server) movable(inv *core.Inventory, selected string) []option {
	var out []option
	for _, x := range inv.Servers {
		if _, ok := s.mover(x.Ref); ok {
			ref := x.Ref.String()
			out = append(out, option{Value: ref, Label: serverLabel(x), Selected: ref == selected})
		}
	}
	return out
}

// transferForm: posted is nil when the form opens.
func (s *Server) transferForm(ctx context.Context, inv *core.Inventory, from, to string, posted url.Values) transferForm {
	d := transferForm{FromRef: from, ToRef: to, From: s.movable(inv, from), To: s.movable(inv, to), Import: s.canImport(), Options: typedOptions(posted), BuildURL: buildPath}
	if from != "" {
		d.BuildURL += "?source=" + url.QueryEscape(from)
	}
	for i, x := range d.From {
		if x.Selected {
			d.FromName = x.Label
		}
		if d.To[i].Selected {
			d.ToName, d.Confirm = x.Label, to[strings.LastIndex(to, ":")+1:]
		}
	}
	if s.AccountBox != nil {
		d.Postgres = postgresForm{Able: true}.typed(posted)
	}
	if from == "" || to == "" {
		return d
	}
	switch {
	case d.FromName == "" || d.ToName == "":
		d.Problem = missingText(inv, from, to)
		return d
	case from == to:
		d.Problem = "Choisis deux serveurs différents."
		return d
	}
	d.Plan = true
	err := func() error {
		src, err := s.place(ctx, inv, from)
		if err != nil {
			return err
		}
		dst, err := s.place(ctx, inv, to)
		if err != nil {
			return err
		}
		if d.Source, err = src.State(ctx); err != nil {
			return err
		}
		if d.Target, err = dst.State(ctx); err != nil {
			return err
		}
		if err := transfer.Check(d.Source, d.Target, false, false); err != nil {
			return err
		}
		d.There = whatIsThere(ctx, dst)
		if d.Options.Clear && !d.There.Can {
			return errNoClear
		}
		d.Setup = s.setupPlan(ctx, src, dst, posted)
		d.Setup.Databases = s.databasePlan(ctx, src, dst, d.Target.DatabaseRoom, posted)
		return nil
	}()
	if errors.Is(err, core.ErrNoPower) {
		d.Problem = "Il manque la clé client d'un des deux panels : ajoute-la dans sa configuration."
	} else if err != nil {
		d.Problem = transferError(err)
	}
	return d
}

func (s *Server) renderTransferForm(w http.ResponseWriter, r *http.Request, status int, d transferForm) {
	_, snap, _ := s.loadInventory(r.Context())
	s.render(w, r, status, "transfer_new", view{Title: "Copier un serveur", Nav: "transfers", Snapshot: snap, Back: transfersPath, Crumbs: []crumb{{"Transferts", transfersPath}}, Data: d})
}

func (s *Server) transferNew(w http.ResponseWriter, r *http.Request) {
	inv, _, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), actionTimeout)
	defer cancel()
	q := r.URL.Query()
	s.renderTransferForm(w, r, http.StatusOK, s.transferForm(ctx, inv, q.Get("source"), q.Get("target"), nil))
}

func (s *Server) transferStart(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.detached(r)
	defer cancel()
	inv, _, err := s.loadInventory(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	from, to := r.PostFormValue("source"), r.PostFormValue("target")
	d := s.transferForm(ctx, inv, from, to, r.PostForm)
	if d.Problem == "" && !d.Plan {
		d.Problem = "Choisis deux serveurs différents."
	}
	if d.Problem == "" && strings.TrimSpace(r.PostFormValue("confirm")) != d.Confirm {
		d.Refused = "L'identifiant retapé n'est pas celui du serveur de destination. Rien n'a été fait."
	}
	by := viewerOf(r).Name()
	t := store.Transfer{ID: rand.Text()[:20], From: d.FromRef, To: d.ToRef, FromName: d.FromName, ToName: d.ToName, By: by, CreatedAt: s.Now().UTC(), State: store.TransferCopying}
	if d.Refused == "" {
		d.Refused = d.Setup.refusedDatabase(d.Target.DatabaseRoom)
	}
	if d.Refused == "" {
		if err := s.applyOptions(d.Options, &t); err != nil {
			d.Refused = err.Error()
		}
	}
	if d.Problem == "" && d.Refused == "" && d.Postgres.Able {
		pg, err := s.postgresCopy(ctx, r.PostForm, nil, false)
		if err == nil && pg != nil {
			t.Postgres = postgresOf(pg)
			t.Access, err = s.sealAccess(t.ID, transfer.Outside{Postgres: pg})
		}
		if err != nil {
			d.Refused = err.Error()
		}
	}
	if d.Problem != "" || d.Refused != "" {
		s.renderTransferForm(w, r, http.StatusUnprocessableEntity, d)
		return
	}
	d.Setup.into(&t)
	err = s.launchCopy(ctx, t)
	if errors.Is(err, store.ErrConflict) {
		d.Problem = "Un des deux serveurs est déjà dans un transfert qui n'est pas terminé."
		s.renderTransferForm(w, r, http.StatusConflict, d)
		return
	}
	if s.tooMany(w, r, err) {
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, transferURL(t.ID), http.StatusSeeOther)
}

func (s *Server) launchCopy(ctx context.Context, t store.Transfer) error {
	from := t.From
	if t.Outside {
		from = t.FromName
	}
	return s.audited(ctx, t.By, "transfer.start", t.To, "from="+from, func() error {
		if err := s.Jobs.Room(ctx, t.By); err != nil {
			return err
		}
		if err := s.transferStore().AddTransfer(ctx, t); err != nil {
			return err
		}
		_, _, err := s.Jobs.Put(ctx, store.Job{Kind: jobCopy, Subject: t.ID, By: t.By, NotBefore: t.StartAt})
		return err
	})
}

// transferRow finds the newest operation of a transfer.
func (s *Server) transferRow(ctx context.Context, t store.Transfer, v *viewer) (transferRow, error) {
	job, err := s.jobOf(ctx, t.ID, v, jobCopy, jobReturn)
	return transferRow{Transfer: t, Job: job}, err
}

// jobOf finds the newest operation about something, nil without one.
func (s *Server) jobOf(ctx context.Context, subject string, v *viewer, kinds ...string) (*jobRow, error) {
	// The open ones first: a long one may be older than all of the last 1000.
	open, err := s.Jobs.Store.OpenJobs(ctx)
	if err != nil {
		return nil, err
	}
	list, err := s.Jobs.Store.Jobs(ctx, 1000) // newest first
	if err != nil {
		return nil, err
	}
	for _, j := range append(open, list...) {
		if j.Subject == subject && slices.Contains(kinds, j.Kind) {
			if x, ok := s.jobRow(j, v, ""); ok {
				return &x, nil
			}
			break
		}
	}
	return nil, nil
}

func (s *Server) findTransfer(w http.ResponseWriter, r *http.Request) (transferRow, bool) {
	t, err := s.transferStore().Transfer(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return transferRow{}, false
	}
	var row transferRow
	if err == nil {
		row, err = s.transferRow(r.Context(), t, viewerOf(r))
	}
	if err != nil {
		s.fail(w, r, err)
		return row, false
	}
	return row, true
}

func (s *Server) transferPage(w http.ResponseWriter, r *http.Request) {
	row, ok := s.findTransfer(w, r)
	if !ok {
		return
	}
	if row.Job != nil && row.Job.Open() {
		w.Header().Set("Refresh", "5")
	}
	inv, snap, _ := s.loadInventory(r.Context())
	var link *transferLink
	domains := 0
	if inv != nil && row.State == store.TransferAccepted {
		ix := s.indexOf(inv)
		ix.who = viewerOf(r)
		link = s.linkAfter(ix, row.Transfer, s.askedService(r.Context(), row.Transfer))
		if canDNS(viewerOf(r)) {
			domains = len(s.movableRecords(r.Context(), inv, row.Transfer)) + len(row.Records)
		}
	}
	s.render(w, r, http.StatusOK, "transfer", view{Title: "Transfert", Nav: "transfers", Snapshot: snap, Back: transfersPath, Crumbs: []crumb{{"Transferts", transfersPath}},
		Data: struct {
			transferRow
			Confirm string
			Link    *transferLink
			Domains int
		}{row, row.To[strings.LastIndex(row.To, ":")+1:], link, domains}})
}

// decide changes the state from what the person saw.
func (s *Server) decide(ctx context.Context, t store.Transfer, state, action, by string, then func(store.Transfer) error) error {
	now := s.Now().UTC()
	t.State, t.DecidedBy, t.DecidedAt = state, by, &now
	return s.audited(ctx, by, action, t.To, "transfer="+t.ID, func() error {
		saved, err := s.transferStore().SaveTransfer(ctx, t)
		if err != nil {
			return err
		}
		return then(saved)
	})
}

func (s *Server) decided(w http.ResponseWriter, r *http.Request, id, said string, err error) {
	switch {
	case errors.Is(err, store.ErrConflict):
		s.notify(r, &flash{Tone: "warn", Title: "Ce transfert a changé entre-temps : voici où il en est."})
	case err != nil:
		s.fail(w, r, err)
		return
	default:
		s.notify(r, &flash{Tone: "ok", Title: said})
	}
	http.Redirect(w, r, transferURL(id), http.StatusSeeOther)
}

func (s *Server) transferAccept(w http.ResponseWriter, r *http.Request) {
	row, ok := s.findTransfer(w, r)
	if !ok {
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	err := error(store.ErrConflict)
	if row.State == store.TransferReady {
		m := &moving{s: s, t: row.Transfer}
		if err := m.startSchedules(ctx); err != nil {
			s.notify(r, &flash{Tone: "error", Title: "Les tâches planifiées n'ont pas pu être activées. Rien n'est décidé : réessaie.", Lines: []string{transferError(err)}})
			http.Redirect(w, r, transferURL(row.ID), http.StatusSeeOther)
			return
		}
		row.Left = m.t.Left
		err = s.decide(ctx, row.Transfer, store.TransferAccepted, "transfer.accept", viewerOf(r).Name(), func(t store.Transfer) error {
			m := &moving{s: s, t: t}
			if inv, _, err := s.loadInventory(ctx); err == nil {
				m.src, _ = s.source(ctx, inv, t)
				if dst, err := s.target(ctx, inv, t); err == nil {
					m.dst = dst
				}
			}
			m.forget(ctx)
			s.settleRequest(ctx, t, tenant.RequestDone)
			if err := m.save(ctx); err != nil {
				return err
			}
			s.Alerts.Progress(ctx, "copie de serveur gardée", []string{"De : " + t.FromName, "Vers : " + t.ToName, "Par : " + t.DecidedBy}, true)
			return nil
		})
	}
	s.decided(w, r, row.ID, "Copie gardée. Le serveur de départ n'a pas été touché : supprime-le toi-même quand tu n'en as plus besoin.", err)
}

func (s *Server) transferReturn(w http.ResponseWriter, r *http.Request) {
	row, ok := s.findTransfer(w, r)
	if !ok {
		return
	}
	if strings.TrimSpace(r.PostFormValue("confirm")) != row.To[strings.LastIndex(row.To, ":")+1:] {
		s.notify(r, &flash{Tone: "error", Title: "L'identifiant retapé n'est pas celui du serveur de destination. Rien n'a été fait."})
		http.Redirect(w, r, transferURL(row.ID), http.StatusSeeOther)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	by, err := viewerOf(r).Name(), error(store.ErrConflict)
	if row.CanReturn() {
		err = s.decide(ctx, row.Transfer, store.TransferReturning, "transfer.return", by, func(t store.Transfer) error {
			_, _, err := s.Jobs.AddFor(ctx, jobReturn, t.ID, by)
			return err
		})
	}
	s.decided(w, r, row.ID, "Retour en arrière lancé.", err)
}
