package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// Servers nobody pays for: those of the team, and the test environments. A
// person says so on the page of the server, or when a clone is made. Rule
// D03 then leaves them alone, until the day they were to be kept.

type ownForm struct {
	Edit, Over  bool
	Uses, From  []option
	Until, Note string

	FromName, FromRef string // the original, when it is still there
	CanCopy           bool
	CopyURL           string
}

func (s *Server) ownForm(ix *index, sv core.Server) ownForm {
	_, sold := ix.linkSrv[sv.Ref.String()]
	f := ownForm{Edit: s.Settings != nil && (!sold || sv.Own != nil) && ix.who != nil && ix.who.CanWrite("infra")}
	o := core.OwnUse{}
	if sv.Own != nil {
		o = *sv.Own
		f.Over = o.Over(s.Now())
	}
	if orig, ok := ix.servers[o.From]; ok {
		f.FromName, f.FromRef = firstNonEmpty(orig.Name, orig.Ref.ID), refURL(orig.Ref)
		_, from := s.mover(orig.Ref)
		_, to := s.mover(sv.Ref)
		f.CanCopy = from && to && f.Edit && !sold
		f.CopyURL = transfersPath + "/nouveau?" + url.Values{"source": {o.From}, "target": {sv.Ref.String()}}.Encode()
	}
	if !f.Edit {
		return f
	}
	f.Uses = options(o.Use, "", "Rien de particulier", core.UseTest, "Environnement de test", core.UseInternal, "Serveur interne")
	f.From = []option{{Label: "Aucun"}}
	for _, x := range ix.inv.Servers {
		if x.Ref != sv.Ref {
			f.From = append(f.From, option{Value: x.Ref.String(), Label: serverLabel(x), Selected: x.Ref.String() == o.From})
		}
	}
	slices.SortStableFunc(f.From[1:], func(a, b option) int { return strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)) })
	if !o.Until.IsZero() {
		f.Until = o.Until.Format(time.DateOnly)
	}
	f.Note = o.Note
	return f
}

var errUntil = errors.New("La date de fin est illisible.")

func (s *Server) ownSave(w http.ResponseWriter, r *http.Request) {
	ix, _ := s.load(w, r)
	if ix == nil {
		return
	}
	sv, ok := ix.servers[r.PathValue("ref")]
	if !ok {
		s.notFound(w, r)
		return
	}
	page := "/infra/serveurs/" + refURL(sv.Ref)
	var own *core.OwnUse
	if use := r.PostFormValue("use"); use != "" {
		until, err := formDate(r.PostForm, "until")
		if err != nil {
			s.settingsRefused(w, r, errUntil.Error(), page)
			return
		}
		own = &core.OwnUse{Use: use, Until: until.Time, Note: r.PostFormValue("note")}
		if from := r.PostFormValue("from"); from != "" && from != sv.Ref.String() {
			if _, ok := ix.servers[from]; !ok {
				s.settingsRefused(w, r, "Le serveur d'origine n'est plus dans l'inventaire.", page)
				return
			}
			own.From = from
		}
	}
	s.changeSetting(w, r, "server.use", sv.Ref.String(), r.PostFormValue("use"), "Enregistré.", page, false, func(ctx context.Context, actor string) error {
		return s.Settings.SaveOwn(ctx, sv.Ref.String(), own, actor)
	})
}

// own is what the new server is for, nil when nothing was ticked.
func (d *buildForm) own() (*core.OwnUse, error) {
	if !d.Test || !d.Uses {
		return nil, nil
	}
	until, err := formDate(url.Values{"until": {d.Until}}, "until")
	if err != nil {
		return nil, errUntil
	}
	return &core.OwnUse{Use: core.UseTest, From: d.FromRef, Until: until.Time}, nil
}
