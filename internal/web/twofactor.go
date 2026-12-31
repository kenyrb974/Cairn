package web

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/qr"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/totp"
)

// Two-factor login (TOTP). An account turns it on in Mon compte: Cairn
// draws a secret, shows it as a QR code, and keeps it in the session
// until a first code from the app confirms it. Ten single-use recovery
// codes are then shown once. Turning it off, or drawing new recovery
// codes, asks for the password and a current code. An administrator can
// remove it from another account (lost phone); `cairn user 2fa-off`
// does the same from the command line.

const (
	recoveryCount = 10
)

type totpSetupData struct {
	QR       template.HTML
	Secret   string
	Error    string
	Required bool
}

func (s *Server) totpView(r *http.Request, status int, problem string) (view, int) {
	_, snap, _ := s.loadInventory(r.Context())
	v := viewerOf(r)
	secret := s.sessions.pendingTOTP(v.sessionID)
	if secret == "" {
		secret = totp.NewSecret()
		s.sessions.setPendingTOTP(v.sessionID, secret)
	}
	d := totpSetupData{Secret: totp.Group(secret), Error: problem, Required: s.RequireTOTP}
	if code, err := qr.EncodeFirst(totp.URIs(s.Brand.Name(), v.Name(), secret)...); err == nil {
		d.QR = template.HTML(code.SVG()) // built here from digits and fixed markup only
	}
	return view{Title: "Double authentification", Nav: "account", Snapshot: snap, Back: "/compte/2fa",
		Crumbs: []crumb{{"Mon compte", "/compte"}}, Data: d}, status
}

func (s *Server) totpSetup(w http.ResponseWriter, r *http.Request) {
	if viewerOf(r).User.HasTOTP() {
		http.Redirect(w, r, "/compte", http.StatusSeeOther)
		return
	}
	v, status := s.totpView(r, http.StatusOK, "")
	s.render(w, r, status, "totp", v)
}

// totpNew draws another secret (the first one was not scanned in time,
// or was seen by someone else).
func (s *Server) totpNew(w http.ResponseWriter, r *http.Request) {
	s.sessions.setPendingTOTP(viewerOf(r).sessionID, totp.NewSecret())
	http.Redirect(w, r, "/compte/2fa", http.StatusSeeOther)
}

// checkPassword guards the 2FA forms; the limiter is shared with the
// password change.
func (s *Server) checkPassword(r *http.Request) (string, bool) {
	v := viewerOf(r)
	if !s.loginLimiter.allow("pw:"+v.Name(), s.Now()) {
		return "Trop de tentatives. Réessaie dans une minute.", false
	}
	if !store.CheckPassword(v.User.PasswordHash, r.PostFormValue("password")) {
		return "Mot de passe incorrect.", false
	}
	return "", true
}

func (s *Server) totpEnable(w http.ResponseWriter, r *http.Request) {
	v := viewerOf(r)
	us, ok := s.userStore()
	if !ok {
		s.fail(w, r, errors.New("no user store"))
		return
	}
	if v.User.HasTOTP() {
		http.Redirect(w, r, "/compte", http.StatusSeeOther)
		return
	}
	secret := s.sessions.pendingTOTP(v.sessionID)
	if secret == "" {
		http.Redirect(w, r, "/compte/2fa", http.StatusSeeOther)
		return
	}
	if problem, ok := s.checkPassword(r); !ok {
		page, _ := s.totpView(r, 0, problem)
		s.render(w, r, http.StatusUnprocessableEntity, "totp", page)
		return
	}
	step, ok := totp.Verify(secret, r.PostFormValue("code"), s.Now())
	if !ok {
		page, _ := s.totpView(r, 0, "Code refusé. Vérifie que l'heure du téléphone est à l'heure, puis tape le code affiché maintenant.")
		s.render(w, r, http.StatusUnprocessableEntity, "totp", page)
		return
	}
	sealed, err := s.sealTOTP(v.Name(), secret)
	if err != nil { // the key file cannot be written, and no variable replaces it
		s.Logf("web: two-factor secret of %s: %v", v.Name(), err)
		page, _ := s.totpView(r, 0, "Rien n'est activé : Cairn ne peut pas chiffrer ce secret. La cause est dans son journal.")
		s.render(w, r, http.StatusInternalServerError, "totp", page)
		return
	}
	codes, hashes := store.NewRecoveryCodes(recoveryCount)
	// MongoDB keeps milliseconds: a finer time would change the session stamp
	// once read back, and close this session before the codes are shown.
	since := s.Now().UTC().Truncate(time.Millisecond)
	ctx, cancel := s.detached(r)
	defer cancel()
	if err := s.audited(ctx, v.Name(), "user.2fa.on", "user:"+v.Name(), "", func() error {
		if err := us.SetTOTP(ctx, v.Name(), sealed, &since, hashes); err != nil {
			return err
		}
		_, err := us.UseTOTPStep(ctx, v.Name(), step) // this code cannot open a session
		return err
	}); err != nil {
		s.fail(w, r, err)
		return
	}
	u := v.User
	u.TOTPSecret, u.TOTPSince = sealed, &since
	s.restartSession(w, r, u, &flash{Tone: "ok",
		Title:  "Double authentification activée. Tes autres sessions sont fermées. Codes de secours, affichés une seule fois : garde-les hors du téléphone, chacun ne sert qu'une fois.",
		Secret: strings.Join(codes, "  ")})
}

func totpContext(user string) string { return "totp:" + user }

func (s *Server) sealTOTP(user, plain string) (string, error) {
	if s.AccountBox == nil {
		return plain, nil
	}
	return s.AccountBox.Seal(plain, totpContext(user))
}

// openTOTP also takes a secret in clear, from before they were sealed.
func (s *Server) openTOTP(u store.User) (string, error) {
	if !secret.Sealed(u.TOTPSecret) {
		return u.TOTPSecret, nil
	}
	if s.AccountBox == nil {
		return "", secret.ErrNoKey
	}
	return s.AccountBox.Open(u.TOTPSecret, totpContext(u.Name))
}

// SealAccounts seals the two-factor secrets an earlier Cairn wrote in
// clear. A failure changes nothing: they keep working as they are.
func (s *Server) SealAccounts(ctx context.Context) error {
	us, ok := s.userStore()
	if !ok || s.AccountBox == nil {
		return nil
	}
	list, err := us.ListUsers(ctx)
	if err != nil {
		return err
	}
	for _, u := range list {
		if !u.HasTOTP() || secret.Sealed(u.TOTPSecret) {
			continue
		}
		sealed, err := s.sealTOTP(u.Name, u.TOTPSecret)
		if err == nil {
			err = us.SealTOTP(ctx, u.Name, u.TOTPSecret, sealed)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) totpDisable(w http.ResponseWriter, r *http.Request) {
	s.totpChange(w, r, false)
}

func (s *Server) totpNewCodes(w http.ResponseWriter, r *http.Request) {
	s.totpChange(w, r, true)
}

// totpChange turns 2FA off, or replaces the recovery codes. Both ask for
// the password and a current code (or a recovery code).
func (s *Server) totpChange(w http.ResponseWriter, r *http.Request, newCodes bool) {
	v := viewerOf(r)
	us, ok := s.userStore()
	if !ok {
		s.fail(w, r, errors.New("no user store"))
		return
	}
	if !v.User.HasTOTP() {
		http.Redirect(w, r, "/compte", http.StatusSeeOther)
		return
	}
	if problem, ok := s.checkPassword(r); !ok {
		s.render(w, r, http.StatusUnprocessableEntity, "account", s.accountView(r, "", problem))
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	_, good, err := s.checkSecondFactor(ctx, us, v.User, r.PostFormValue("code"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !good {
		s.render(w, r, http.StatusUnprocessableEntity, "account", s.accountView(r, "", "Code incorrect ou déjà utilisé."))
		return
	}
	if newCodes {
		codes, hashes := store.NewRecoveryCodes(recoveryCount)
		if err := s.audited(ctx, v.Name(), "user.2fa.codes", "user:"+v.Name(), "nouveaux codes de secours", func() error {
			return us.SetTOTP(ctx, v.Name(), v.User.TOTPSecret, v.User.TOTPSince, hashes)
		}); err != nil {
			s.fail(w, r, err)
			return
		}
		s.notify(r, &flash{Tone: "ok", Title: "Nouveaux codes de secours, affichés une seule fois. Les anciens ne servent plus.", Secret: strings.Join(codes, "  ")})
		http.Redirect(w, r, "/compte", http.StatusSeeOther)
		return
	}
	if err := s.audited(ctx, v.Name(), "user.2fa.off", "user:"+v.Name(), "par l'utilisateur", func() error {
		return us.SetTOTP(ctx, v.Name(), "", nil, nil)
	}); err != nil {
		s.fail(w, r, err)
		return
	}
	u := v.User
	u.TOTPSecret, u.TOTPSince, u.RecoveryCodes = "", nil, nil
	s.restartSession(w, r, u, &flash{Tone: "warn", Title: "Double authentification désactivée : la connexion ne demande plus que le mot de passe. Tes autres sessions sont fermées."})
}

// restartSession closes every session of the account and opens a new one
// for this browser, after a change of password or second factor.
func (s *Server) restartSession(w http.ResponseWriter, r *http.Request, u store.User, f *flash) {
	if err := s.sessions.dropUser(r.Context(), u.Name); err != nil {
		s.fail(w, r, err)
		return
	}
	sess := s.startSession(w, r, u, proof{})
	if sess == nil {
		return
	}
	s.sessions.setFlash(sess.id, f)
	http.Redirect(w, r, "/compte", http.StatusSeeOther)
}

// userTOTPOff lets an administrator remove the second factor of another
// account whose phone is lost.
func (s *Server) userTOTPOff(w http.ResponseWriter, r *http.Request) {
	us, name, ok := s.userTarget(w, r)
	if !ok {
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	if err := s.audited(ctx, viewerOf(r).Name(), "user.2fa.off", "user:"+name, "retirée par un administrateur", func() error {
		return us.SetTOTP(ctx, name, "", nil, nil)
	}); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.sessions.dropUser(ctx, name); err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Double authentification retirée pour « " + name + " » : ses sessions sont fermées, il se connecte avec son mot de passe et peut la réactiver dans Mon compte."})
	http.Redirect(w, r, "/systeme/comptes", http.StatusSeeOther)
}
