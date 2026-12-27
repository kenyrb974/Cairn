package web

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/transfer"
)

// A server that lives at another provider, copied over one of ours. Its
// access is sealed with the key of the console, and erased at the end.

const importPath = transfersPath + "/importer"

// OutsideSource opens a server that is not in the inventory. name is for
// people: it holds no secret.
type OutsideSource func(o transfer.Outside) (src core.Source, name string, err error)

func (s *Server) canImport() bool { return s.Outside != nil && s.AccountBox != nil }

func accessContext(id string) string { return "transfer:" + id }

func (s *Server) sealAccess(id string, o transfer.Outside) (string, error) {
	raw, err := json.Marshal(o)
	if err != nil {
		return "", err
	}
	return s.AccountBox.Seal(string(raw), accessContext(id))
}

func (s *Server) outside(t store.Transfer) (core.Source, error) {
	if !s.canImport() || t.Access == "" {
		return nil, errors.New("l'accès au serveur de départ n'est plus là")
	}
	raw, err := s.AccountBox.Open(t.Access, accessContext(t.ID))
	if err != nil {
		return nil, err
	}
	var o transfer.Outside
	if err := json.Unmarshal([]byte(raw), &o); err != nil {
		return nil, err
	}
	src, _, err := s.openOutside(o)
	return src, err
}

// openOutside opens another provider, or one of our own backups.
func (s *Server) openOutside(o transfer.Outside) (core.Source, string, error) {
	if o.Backup == nil {
		src, name, err := s.Outside(o)
		if err != nil {
			return nil, "", err
		}
		return outsideSource{src}, name, nil
	}
	ref := *o.Backup
	if s.Operator == nil {
		return nil, "", errNoOperator
	}
	a, _ := s.Operator.Adapter(ref.Instance)
	from, ok := a.(core.BackupReader)
	if !ok {
		return nil, "", errors.New("cette source de sauvegardes n'est plus là, ou ne permet pas de lire ses fichiers")
	}
	return transfer.NewBackup(from, ref.ID, o.Folder), "Sauvegarde · " + ref.ID[strings.LastIndex(ref.ID, "/")+1:], nil
}

// storedBackup finds a backup that Cairn can put back.
func storedBackup(inv *core.Inventory, is func(core.Backup) bool) *core.Backup {
	for i := range inv.Backups {
		if b := &inv.Backups[i]; b.Stored() && is(*b) {
			return b
		}
	}
	return nil
}

// outsideSource explains what the other provider refuses: the sentences
// for our own panels would send people to the wrong place.
type outsideSource struct{ core.Source }

func outsideError(err error) error {
	var se *httpx.StatusError
	if !errors.As(err, &se) {
		return err
	}
	switch se.Code {
	case http.StatusUnauthorized, http.StatusForbidden:
		return errors.New("L'autre hébergeur refuse la clé : crée une clé API dans ton compte sur son panel, avec un accès aux sauvegardes.")
	case http.StatusNotFound:
		return errors.New("L'autre hébergeur ne trouve pas ce serveur avec cette clé.")
	case http.StatusConflict:
		return errors.New("Le serveur de départ est suspendu, en installation ou en restauration chez l'autre hébergeur.")
	}
	return err
}

func (o outsideSource) State(ctx context.Context) (core.PlaceState, error) {
	st, err := o.Source.State(ctx)
	return st, outsideError(err)
}

func (o outsideSource) Snapshot(ctx context.Context, name string) (string, error) {
	id, err := o.Source.Snapshot(ctx, name)
	return id, outsideError(err)
}

func (o outsideSource) HasSnapshot(ctx context.Context, id string) (bool, error) {
	ok, err := o.Source.HasSnapshot(ctx, id)
	return ok, outsideError(err)
}

func (o outsideSource) OpenSnapshot(ctx context.Context, id string) (io.ReadCloser, error) {
	r, err := o.Source.OpenSnapshot(ctx, id)
	return r, outsideError(err)
}

const gone = "Cette sauvegarde n'existe plus, ou n'est plus rattachée au serveur de ce client."

type importForm struct {
	To      []option
	Request *requestRow // nil: the staff gives the address itself
	Backup  *backupRow  // to put back, instead of an address
	Folder  string
	Address string // of an SFTP server only: the others may hold a token
	HostKey string // of an SFTP server, to compare then send again
	Compare bool   // the server a customer asks for: its fingerprint is for us to compare
	Options copyOptions
	Problem string
}

func (s *Server) renderImport(w http.ResponseWriter, r *http.Request, status int, inv *core.Inventory, d importForm) {
	target := firstNonEmpty(r.PostFormValue("target"), r.URL.Query().Get("target"))
	if d.Request != nil && target == "" {
		target = d.Request.Target
	}
	title := "Importer un serveur"
	if d.Backup != nil {
		title = "Restaurer une sauvegarde"
		if target == "" && d.Backup.Target != nil {
			target = d.Backup.Target.String()
		}
	}
	d.To = s.movable(inv, target)
	_, snap, _ := s.loadInventory(r.Context())
	s.render(w, r, status, "transfer_import", view{Title: title, Nav: "transfers", Snapshot: snap, Back: transfersPath, Crumbs: []crumb{{"Transferts", transfersPath}}, Data: d})
}

func (s *Server) importNew(w http.ResponseWriter, r *http.Request) {
	inv, _, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	q, ok := s.askedFor(w, r, inv)
	if !ok {
		return
	}
	b, ok := s.toRestore(w, r, inv, q)
	if ok {
		d := importForm{Request: q, Backup: b}
		if q != nil && q.Backup == "" {
			// Unreadable: said when the copy is started.
			if o, err := s.requestAccess(q.Request); err == nil {
				d.Folder, d.Compare = o.Folder, asksToCompare(o)
			}
		}
		s.renderImport(w, r, http.StatusOK, inv, d)
	}
}

// asksToCompare: the customer gave no fingerprint, a person here has to.
func asksToCompare(o transfer.Outside) bool {
	return transfer.IsSFTP(o.Address) && o.HostKey == ""
}

// toRestore finds the backup a form is about, nil without one. The one a
// customer asks for must still be of the server of their service. false: the
// answer is already written.
func (s *Server) toRestore(w http.ResponseWriter, r *http.Request, inv *core.Inventory, q *requestRow) (*backupRow, bool) {
	var b *core.Backup
	switch ref := r.FormValue("sauvegarde"); {
	case q != nil && q.Backup == "", q == nil && ref == "":
		return nil, true
	case q != nil:
		if q.Target != "" {
			b = storedBackup(inv, func(b core.Backup) bool {
				return tenant.BackupID(b.Ref) == q.Backup && b.Target != nil && b.Target.String() == q.Target
			})
		}
		if b == nil {
			return nil, true // the form explains, and lets refuse
		}
	default:
		if b = storedBackup(inv, func(b core.Backup) bool { return b.Ref.String() == ref }); b == nil {
			s.notFound(w, r)
			return nil, false
		}
	}
	row := newIndex(inv).backupRow(*b)
	return &row, true
}

// importStart checks both sides before it writes anything. The key is not
// shown again, nor a link that is worth one.
func (s *Server) importStart(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.detached(r)
	defer cancel()
	inv, _, err := s.loadInventory(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	q, ok := s.askedFor(w, r, inv)
	if !ok {
		return
	}
	b, ok := s.toRestore(w, r, inv, q)
	if !ok {
		return
	}
	o := transfer.Outside{Address: strings.TrimSpace(r.PostFormValue("address")), Key: strings.TrimSpace(r.PostFormValue("key")), SSHKey: strings.TrimSpace(r.PostFormValue("ssh_key")), Folder: strings.TrimSpace(r.PostFormValue("folder"))}
	print := strings.TrimSpace(r.PostFormValue("host_key"))
	shown := importForm{}
	refuse := func(status int, problem string) {
		d := shown
		d.Folder, d.Options, d.Problem, d.Request, d.Backup = o.Folder, typedOptions(r.PostForm), problem, q, b
		s.renderImport(w, r, status, inv, d)
	}
	switch {
	case b != nil:
		o = transfer.Outside{Backup: &b.Ref, Folder: o.Folder}
	case q != nil && q.Backup != "":
		refuse(http.StatusUnprocessableEntity, gone)
		return
	case q != nil:
		asked, err := s.requestAccess(q.Request)
		if err != nil {
			refuse(http.StatusUnprocessableEntity, transferError(err))
			return
		}
		o.Address, o.Key, o.SSHKey, o.HostKey = asked.Address, asked.Key, asked.SSHKey, asked.HostKey
		shown.Compare = asksToCompare(asked)
	}
	switch {
	case !transfer.IsSFTP(o.Address):
		o.SSHKey = ""
	case len(o.SSHKey) > transfer.MaxSSHKey:
		refuse(http.StatusUnprocessableEntity, transfer.ErrKeyFormat.Error())
		return
	case o.HostKey == "":
		o.HostKey, shown.HostKey = print, print
	}
	by := viewerOf(r).Name()
	t := store.Transfer{ID: rand.Text()[:20], To: r.PostFormValue("target"), By: by, CreatedAt: s.Now().UTC(), State: store.TransferCopying, Outside: true}
	t.From = "outside:" + t.ID // never the same twice: nothing to reserve
	if q != nil {
		t.Request = q.ID
	}
	confirm := ""
	for _, x := range s.movable(inv, t.To) {
		if x.Selected {
			t.ToName, confirm = x.Label, t.To[strings.LastIndex(t.To, ":")+1:]
		}
	}
	if err := s.applyOptions(typedOptions(r.PostForm), &t); err != nil {
		refuse(http.StatusUnprocessableEntity, err.Error())
		return
	}
	u, err := url.Parse(o.Address)
	switch {
	case b != nil:
	case err == nil && u.Host != "" && transfer.IsSFTP(o.Address):
		if _, secret := u.User.Password(); !secret && q == nil {
			shown.Address = o.Address
		}
	case err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil:
		refuse(http.StatusUnprocessableEntity, "Donne une adresse complète, qui commence par https:// ou sftp://.")
		return
	}
	switch {
	case confirm == "":
		refuse(http.StatusUnprocessableEntity, "Choisis le serveur de destination.")
		return
	case strings.TrimSpace(r.PostFormValue("confirm")) != confirm:
		refuse(http.StatusUnprocessableEntity, "L'identifiant retapé n'est pas celui du serveur de destination. Rien n'a été fait.")
		return
	}
	err = func() error {
		src, name, err := s.openOutside(o)
		if err != nil {
			return err
		}
		t.FromName = name
		from, err := src.State(ctx)
		if err != nil {
			return err
		}
		dst, err := s.place(ctx, inv, t.To)
		if err != nil {
			return err
		}
		to, err := dst.State(ctx)
		if err != nil {
			return err
		}
		if err := transfer.Check(from, to, false, false); err != nil {
			return err
		}
		if _, ok := src.(core.Tuned); ok {
			if _, ok := dst.(core.Tuner); ok {
				t.EveryVariable, t.Schedules = r.PostFormValue("variables") == "1", r.PostFormValue("schedules") == "1"
			}
		}
		t.Access, err = s.sealAccess(t.ID, o)
		return err
	}()
	var key *transfer.HostKeyError
	if errors.As(err, &key) && key.Expected == "" {
		shown.HostKey = key.Shown
		again := "retape le mot de passe ou la clé et relance. Rien de secret n'a été envoyé."
		if q != nil {
			again = "relance. Rien de secret n'a été envoyé."
		}
		refuse(http.StatusUnprocessableEntity, "Le serveur SFTP montre l'empreinte "+key.Shown+". Compare-la avec celle que donne l'autre hébergeur : si c'est la même, "+again)
		return
	}
	if err != nil {
		refuse(http.StatusUnprocessableEntity, transferError(err))
		return
	}
	if err = s.launchCopy(ctx, t); errors.Is(err, store.ErrConflict) {
		refuse(http.StatusConflict, "Un des deux serveurs est déjà dans un transfert qui n'est pas terminé.")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if q != nil {
		s.closeRequest(ctx, q.Request, tenant.RequestWaiting, tenant.RequestAccepted, by, "")
	}
	http.Redirect(w, r, transferURL(t.ID), http.StatusSeeOther)
}
