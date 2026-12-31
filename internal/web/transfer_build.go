package web

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/transfer"
)

// A copy into a server that does not exist yet: Cairn asks the panel for one
// like the source, then copies as usual. It never deletes it.

const (
	buildPath    = transfersPath + "/creer"
	installWait  = time.Hour
	installEvery = 5 * time.Second
)

type buildForm struct {
	From     []option
	FromRef  string
	FromName string
	Confirm  string
	Plan     bool
	Source   core.PlaceState
	Nodes    []option
	Ports    int
	// As typed.
	Name, Memory, Disk, CPU string
	Test                    bool      // it will be a test environment
	Until                   string    // of that, as typed
	Uses                    bool      // the console can keep it
	Setup                   setupPlan // the schedules and the databases
	Options                 copyOptions
	Problem, Refused        string
	mold                    core.Mold
	from                    core.Server
	by                      core.Builder
}

func (s *Server) builder(ref core.SourceRef) (core.Builder, bool) {
	m, _ := s.mover(ref)
	b, ok := m.(core.Builder)
	return b, ok
}

// nodeOptions are the nodes of the same panel, with what the last inventory
// saw left on each.
func nodeOptions(inv *core.Inventory, ref core.SourceRef, selected string) []option {
	var out []option
	for _, n := range inv.Nodes {
		if n.Ref.System != ref.System || n.Ref.Instance != ref.Instance || n.Maintenance {
			continue
		}
		label := fmt.Sprintf("%s · %d port(s) libre(s)", firstNonEmpty(n.Name, n.Ref.ID), max(n.AllocationsTotal-n.AllocationsUsed, 0))
		if r := n.Resources; r != nil {
			label += fmt.Sprintf(" · %s de mémoire et %s de disque libres", transfer.Size(max(r.MemoryLimit-r.MemorySold, 0)*mega), transfer.Size(max(r.DiskLimit-r.DiskSold, 0)*mega))
		}
		out = append(out, option{Value: n.Ref.ID, Label: label, Selected: n.Ref.ID == selected})
	}
	return out
}

func (s *Server) buildForm(ctx context.Context, inv *core.Inventory, from string, posted url.Values) buildForm {
	d := buildForm{FromRef: from, Options: typedOptions(posted)}
	d.Options.Clear = false // it is new
	for _, o := range s.movable(inv, from) {
		i := slices.IndexFunc(inv.Servers, func(x core.Server) bool { return x.Ref.String() == o.Value })
		b, ok := s.builder(inv.Servers[i].Ref)
		if !ok {
			continue
		}
		d.From = append(d.From, o)
		if o.Selected {
			d.FromName, d.from, d.by, d.Confirm = o.Label, inv.Servers[i], b, inv.Servers[i].Ref.ID
		}
	}
	if from == "" {
		return d
	}
	if d.by == nil {
		d.Problem = "Ce serveur n'est plus dans l'inventaire."
		return d
	}
	err := func() error {
		src, err := s.place(ctx, inv, from)
		if err != nil {
			return err
		}
		if d.Source, err = src.State(ctx); err != nil {
			return err
		}
		// The new one is empty, stopped, and has room for what a copy needs.
		if err := transfer.Check(d.Source, core.PlaceState{Power: "offline", Snapshots: transfer.NeedTarget}, false, false); err != nil {
			return err
		}
		if d.mold, err = d.by.Mold(ctx, d.from.Ref.ID); err != nil {
			return err
		}
		if t, ok := src.(core.Tuned); ok && s.AccountBox != nil {
			setup, err := t.Setup(ctx)
			if err != nil {
				return err
			}
			for _, x := range setup.Schedules {
				d.Setup.Schedules = append(d.Setup.Schedules, x.Name)
			}
			d.Setup.Carry = len(setup.Schedules) > 0 && (posted == nil || posted.Get("schedules") == "1")
		}
		d.Setup.Databases = s.databasePlan(ctx, src, nil, d.mold.Databases, posted)
		return nil
	}()
	if errors.Is(err, core.ErrNoPower) {
		d.Problem = "Il manque la clé client d'un des deux panels : ajoute-la dans sa configuration."
	} else if err != nil {
		d.Problem = transferError(err)
	}
	if d.Problem != "" {
		return d
	}
	d.Plan, d.Ports = true, len(d.mold.Ports)
	node := d.from.NodeID
	d.Uses = s.Settings != nil
	d.Test, d.Until = posted.Get("test") == "1", strings.TrimSpace(posted.Get("until"))
	d.Name, d.Memory, d.Disk, d.CPU = d.mold.Name+" (copie)", strconv.FormatInt(d.mold.MemoryMB, 10), strconv.FormatInt(d.mold.DiskMB, 10), strconv.FormatInt(d.mold.CPU, 10)
	if posted != nil {
		node = posted.Get("node")
		d.Name, d.Memory, d.Disk, d.CPU = strings.TrimSpace(posted.Get("name")), strings.TrimSpace(posted.Get("memory")), strings.TrimSpace(posted.Get("disk")), strings.TrimSpace(posted.Get("cpu"))
	}
	d.Nodes = nodeOptions(inv, d.from.Ref, node)
	return d
}

// molded reads what was typed, and asks the node whether it fits.
func (d *buildForm) molded(ctx context.Context) (node string, err error) {
	i := slices.IndexFunc(d.Nodes, func(o option) bool { return o.Selected })
	if i < 0 {
		return "", errors.New("Choisis la machine du nouveau serveur.")
	}
	node = d.Nodes[i].Value
	if d.Name == "" || utf8.RuneCountInString(d.Name) > 191 {
		return "", errors.New("Donne un nom au nouveau serveur, de 191 caractères au plus.")
	}
	d.mold.Name = d.Name
	for _, x := range []struct {
		typed string
		into  *int64
	}{{d.Memory, &d.mold.MemoryMB}, {d.Disk, &d.mold.DiskMB}, {d.CPU, &d.mold.CPU}} {
		n, err := strconv.ParseInt(x.typed, 10, 64)
		if err != nil || n < 0 || n > 1<<30 {
			return "", errors.New("La mémoire, le disque et le processeur sont des nombres entiers, 0 pour sans limite.")
		}
		*x.into = n
	}
	if d.mold.DiskMB > 0 && d.mold.DiskMB*mega < d.Source.DiskUsed {
		return "", fmt.Errorf("Le disque du nouveau serveur est trop petit : il y a %s à copier.", transfer.Size(d.Source.DiskUsed))
	}
	room, err := d.by.NodeRoom(ctx, node)
	switch {
	case err != nil:
		return "", err
	case room.Closed:
		return "", errors.New("Cette machine est en maintenance sur le panel.")
	case room.Ports < max(d.Ports, 1):
		return "", fmt.Errorf("Il faut %d port(s) libre(s) sur cette machine et il en reste %d : ajoutes-en sur le panel.", max(d.Ports, 1), room.Ports)
	case room.MemoryMB >= 0 && d.mold.MemoryMB > room.MemoryMB:
		return "", fmt.Errorf("Il ne reste que %s de mémoire à donner sur cette machine.", transfer.Size(room.MemoryMB*mega))
	case room.DiskMB >= 0 && d.mold.DiskMB > room.DiskMB:
		return "", fmt.Errorf("Il ne reste que %s de disque à donner sur cette machine.", transfer.Size(room.DiskMB*mega))
	}
	d.mold.Snapshots = max(d.mold.Snapshots, transfer.NeedTarget)
	// A port written in a variable follows the ports of the new server.
	for k, v := range d.mold.Environment {
		if n, err := strconv.Atoi(v); err == nil && transfer.Own(k) && slices.Contains(d.mold.Ports, n) {
			d.mold.Follow = append(d.mold.Follow, k)
		}
	}
	return node, nil
}

func (s *Server) renderBuild(w http.ResponseWriter, r *http.Request, status int, d buildForm) {
	_, snap, _ := s.loadInventory(r.Context())
	s.render(w, r, status, "transfer_build", view{Title: "Copier dans un nouveau serveur", Nav: "transfers", Snapshot: snap, Back: transfersPath, Crumbs: []crumb{{"Transferts", transfersPath}}, Data: d})
}

func (s *Server) buildNew(w http.ResponseWriter, r *http.Request) {
	inv, _, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), actionTimeout)
	defer cancel()
	q := r.URL.Query()
	d := s.buildForm(ctx, inv, q.Get("source"), nil)
	// The page that empties a machine already chose where it goes.
	if to := q.Get("node"); slices.ContainsFunc(d.Nodes, func(o option) bool { return o.Value == to }) {
		for i := range d.Nodes {
			d.Nodes[i].Selected = d.Nodes[i].Value == to
		}
	}
	s.renderBuild(w, r, http.StatusOK, d)
}

func (s *Server) buildStart(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.detached(r)
	defer cancel()
	inv, _, err := s.loadInventory(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := s.buildForm(ctx, inv, r.PostFormValue("source"), r.PostForm)
	if d.Problem == "" && !d.Plan {
		d.Problem = "Choisis le serveur à copier."
	}
	if d.Problem != "" {
		s.renderBuild(w, r, http.StatusUnprocessableEntity, d)
		return
	}
	by := viewerOf(r).Name()
	t := store.Transfer{ID: rand.Text()[:20], From: d.FromRef, FromName: d.FromName, By: by, CreatedAt: s.Now().UTC(), State: store.TransferCopying, Built: true}
	node := ""
	var own *core.OwnUse
	err = func() error {
		if strings.TrimSpace(r.PostFormValue("confirm")) != d.Confirm {
			return errors.New("L'identifiant retapé n'est pas celui du serveur à copier. Rien n'a été fait.")
		}
		if why := d.Setup.refusedDatabase(d.mold.Databases); why != "" {
			return errors.New(why)
		}
		if err := s.applyOptions(d.Options, &t); err != nil {
			return err
		}
		if own, err = d.own(); err != nil {
			return err
		}
		if node, err = d.molded(ctx); err != nil {
			return errors.New(transferError(err))
		}
		// What launchCopy would refuse, before a server is made for nothing.
		list, err := s.transferStore().Transfers(ctx, transfersShown)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(list, func(x store.Transfer) bool { return x.Open() && (x.From == t.From || x.To == t.From) }) {
			return errors.New("Ce serveur est déjà dans un transfert qui n'est pas terminé.")
		}
		return nil
	}()
	if err != nil {
		d.Refused = err.Error()
		s.renderBuild(w, r, http.StatusUnprocessableEntity, d)
		return
	}
	if s.tooMany(w, r, s.Jobs.Room(ctx, by)) {
		return
	}
	var made core.Server
	var ports []int
	err = s.audited(ctx, by, "server.create", d.FromRef, "node="+node+" name="+strconv.Quote(d.Name), func() (err error) {
		made, ports, err = d.by.Build(ctx, d.mold, node)
		return err
	})
	if err != nil {
		d.Refused = buildError(err)
		s.renderBuild(w, r, http.StatusUnprocessableEntity, d)
		return
	}
	t.To, t.ToName = made.Ref.String(), serverLabel(made)
	if own != nil {
		if err := s.audited(ctx, by, "server.use", t.To, own.Use, func() error { return s.Settings.SaveOwn(ctx, t.To, own, by) }); err != nil {
			s.Logf("web: usage du serveur créé %s : %v", t.To, err) // it can be said again on its page
		}
	}
	for i, p := range d.mold.Ports {
		if i < len(ports) && ports[i] != p {
			t.Ports = append(t.Ports, store.TransferPorts{From: p, To: ports[i]})
		}
	}
	d.Setup.into(&t)
	if err := s.launchCopy(ctx, t); err != nil {
		s.Logf("web: copie vers le serveur créé %s : %v", t.To, err)
		d.Refused = "Le serveur " + t.ToName + " a été créé, mais la copie n'a pas pu commencer. Lance-la avec « Copier un serveur », ou supprime-le sur le panel."
		s.renderBuild(w, r, http.StatusConflict, d)
		return
	}
	s.background(s.refreshQuietly)
	http.Redirect(w, r, transferURL(t.ID), http.StatusSeeOther)
}

// answered: the panel refused, so it did nothing.
func answered(err error) bool {
	var se *httpx.StatusError
	return errors.As(err, &se) && se.Code >= 400 && se.Code < 500
}

// buildError: when the panel did not answer, a server may be there.
func buildError(err error) string {
	var no *core.Refusal
	switch {
	case errors.As(err, &no):
		return "Il n'y a plus assez de ports libres sur cette machine. Rien n'a été créé."
	case answered(err):
		return "Le panel a refusé de créer le serveur, rien n'a été fait. La clé Application doit pouvoir écrire les serveurs. Réponse : " + truncateRunes(err.Error(), 300)
	}
	return "Le panel n'a pas répondu jusqu'au bout : regarde sur le panel si le serveur a été créé avant de recommencer."
}

// installed waits until the panel has prepared the new server.
func (m *moving) installed(ctx context.Context, p *jobs.Progress) error {
	end := time.Now().Add(installWait)
	for {
		st, err := m.dst.State(ctx)
		if err != nil {
			return err
		}
		if !st.Busy {
			return nil
		}
		if time.Now().After(end) {
			return errors.New("le panel n'a pas fini d'installer le nouveau serveur au bout d'une heure : regarde son installation sur le panel, puis reprends")
		}
		p.Note("Le panel installe le serveur")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(installEvery):
		}
	}
}
