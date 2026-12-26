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
	src, _, err := s.Outside(o)
	if err != nil {
		return nil, err
	}
	return outsideSource{src}, nil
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

type importForm struct {
	To      []option
	Request *requestRow // nil: the staff gives the address itself
	Folder  string
	Address string // of an SFTP server only: the others may hold a token
	HostKey string // of an SFTP server, to compare then send again
	Options copyOptions
	Problem string
}

func (s *Server) renderImport(w http.ResponseWriter, r *http.Request, status int, inv *core.Inventory, d importForm) {
	target := firstNonEmpty(r.PostFormValue("target"), r.URL.Query().Get("target"))
	if d.Request != nil && target == "" {
		target = d.Request.Target
	}
	d.To = s.movable(inv, target)
	_, snap, _ := s.loadInventory(r.Context())
	s.render(w, r, status, "transfer_import", view{Title: "Importer un serveur", Nav: "transfers", Snapshot: snap, Back: transfersPath, Crumbs: []crumb{{"Transferts", transfersPath}}, Data: d})
}

func (s *Server) importNew(w http.ResponseWriter, r *http.Request) {
	inv, _, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	q, ok := s.askedFor(w, r, inv)
	if ok {
		s.renderImport(w, r, http.StatusOK, inv, importForm{Request: q})
	}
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
	o := transfer.Outside{Address: strings.TrimSpace(r.PostFormValue("address")), Key: strings.TrimSpace(r.PostFormValue("key")), Folder: strings.TrimSpace(r.PostFormValue("folder"))}
	if o.HostKey = strings.TrimSpace(r.PostFormValue("host_key")); !transfer.IsSFTP(o.Address) {
		o.HostKey = ""
	}
	shown := importForm{HostKey: o.HostKey}
	refuse := func(status int, problem string) {
		d := shown
		d.Folder, d.Options, d.Problem, d.Request = o.Folder, typedOptions(r.PostForm), problem, q
		s.renderImport(w, r, status, inv, d)
	}
	if q != nil {
		asked, err := s.requestAccess(q.Request)
		if err != nil {
			refuse(http.StatusUnprocessableEntity, transferError(err))
			return
		}
		o.Address, o.Key = asked.Address, asked.Key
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
	case err == nil && u.Host != "" && transfer.IsSFTP(o.Address) && q == nil:
		if _, secret := u.User.Password(); !secret {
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
		src, name, err := s.Outside(o)
		if err != nil {
			return err
		}
		t.FromName = name
		from, err := outsideSource{src}.State(ctx)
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
		refuse(http.StatusUnprocessableEntity, "Le serveur SFTP montre l'empreinte "+key.Shown+". Compare-la avec celle que donne l'autre hébergeur : si c'est la même, retape le mot de passe et relance. Le mot de passe n'a pas été envoyé.")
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
