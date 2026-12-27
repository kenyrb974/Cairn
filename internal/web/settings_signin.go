package web

import (
	"context"
	"net/http"
	"time"

	"github.com/kenyrb974/cairn/internal/settings"
)

// Configuration of the external sign-in of the team (see external.go).

type signInData struct {
	URL       string // in the form
	Ready     string // the address in force, "" before the first one
	Providers []signInRow
	New       settings.SignInProvider
	Version   int
	URLError  string
	AddError  string
}

type signInRow struct {
	settings.SignInProvider
	Callback string
	Logout   string
	Linked   int
}

func (s *Server) renderSignIn(w http.ResponseWriter, r *http.Request, code int, change func(*signInData)) {
	st := s.Settings.State()
	d := signInData{URL: st.SignIn.URL, Ready: st.SignIn.URL, Version: st.SignInMeta.Version}
	if d.URL == "" && s.secure(r) {
		d.URL = "https://" + r.Host + mountOf(r) // a proposal, saved only if the form is sent
	}
	linked := map[string]int{}
	if us, ok := s.userStore(); ok {
		list, err := us.ListUsers(r.Context())
		if err != nil {
			s.fail(w, r, err)
			return
		}
		for _, u := range list {
			for _, i := range u.Identities {
				if u.DisabledAt == nil {
					linked[i.Issuer]++
				}
			}
		}
	}
	for _, p := range st.SignIn.Providers {
		d.Providers = append(d.Providers, signInRow{p, st.SignIn.CallbackURL(p.ID), st.SignIn.LogoutURL(p.ID), linked[p.Issuer]})
	}
	if change != nil {
		change(&d)
	}
	s.render(w, r, code, "settings_signin", s.settingsView(r, "Connexion de l'équipe", d))
}

func (s *Server) signInSettings(w http.ResponseWriter, r *http.Request) {
	s.renderSignIn(w, r, http.StatusOK, nil)
}

func (s *Server) signInSaveURL(w http.ResponseWriter, r *http.Request) {
	addr, err := s.Settings.PrepareSignInURL(r.PostFormValue("url"))
	if err != nil {
		s.renderSignIn(w, r, http.StatusUnprocessableEntity, func(d *signInData) { d.URL, d.URLError = r.PostFormValue("url"), s.settingError(err) })
		return
	}
	s.changeSetting(w, r, "settings.signin", "setting:signin", addr, "Adresse de la console enregistrée.", signInPath, false, func(ctx context.Context, actor string) error {
		return s.Settings.SaveSignInURL(ctx, addr, formVersion(r), actor)
	})
}

func (s *Server) signInAdd(w http.ResponseWriter, r *http.Request) {
	p, err := s.Settings.PrepareProvider(settings.SignInProvider{ID: r.PostFormValue("id"), Label: r.PostFormValue("label"), Issuer: r.PostFormValue("issuer"),
		ClientID: r.PostFormValue("client_id"), ClientSecret: r.PostFormValue("client_secret")})
	refuse := func(code int, text string) {
		s.renderSignIn(w, r, code, func(d *signInData) { d.New, d.AddError = p, text })
	}
	if err != nil {
		refuse(http.StatusUnprocessableEntity, s.settingError(err))
		return
	}
	if !s.testLimiter.allow(viewerOf(r).Name(), s.Now()) {
		refuse(http.StatusTooManyRequests, "Trop de tentatives. Réessaie dans une minute.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := s.external.client.Check(ctx, p.Issuer); err != nil {
		s.Logf("web: connexion externe %s: %v", p.ID, err)
		refuse(http.StatusUnprocessableEntity, s.settingError(settings.ExplainProvider(err)))
		return
	}
	s.changeSetting(w, r, "settings.signin", "setting:signin", "ajout "+p.ID+", "+p.Issuer,
		"Fournisseur ajouté. Son adresse répond ; le secret, lui, n'est vérifié qu'à la première connexion : essaie-la en liant ton compte dans Mon compte.",
		signInPath, false, func(ctx context.Context, actor string) error {
			return s.Settings.AddProvider(ctx, p, formVersion(r), actor)
		})
}

func (s *Server) signInRemove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	issuer := ""
	for _, p := range s.signIn().Providers {
		if p.ID == id {
			issuer = p.Issuer
		}
	}
	s.changeSetting(w, r, "settings.signin", "setting:signin", "retrait "+id,
		"Fournisseur retiré, son secret est effacé de Cairn et les sessions qu'il avait ouvertes sont fermées. L'équipe se connecte avec ses mots de passe.",
		signInPath, false, func(ctx context.Context, actor string) error {
			err := s.Settings.RemoveProvider(ctx, id, formVersion(r), actor)
			if err == nil && issuer != "" {
				err = s.sessions.dropIssuer(ctx, issuer)
			}
			return err
		})
}
