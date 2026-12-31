package portal

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/qr"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/totp"
	"github.com/kenyrb974/cairn/internal/webkit"
)

// The second factor of a sign-in by password (TOTP). A customer turns it
// on in Mon compte, with a first code that proves their app has the
// secret, then gets ten single-use codes for a lost phone. An external
// sign-in does not ask for it: the provider has its own.

const (
	recoveryCount   = 10
	challengeTTL    = 5 * time.Minute
	challengeMisses = 5
	pendingTTL      = 30 * time.Minute
)

// challenge is a sign-in whose password was right, waiting for its code.
type challenge struct {
	account, stamp, next string
	created              time.Time
	misses               int
}

// pending is a secret shown and not confirmed yet, by session.
type pending struct {
	secret  string
	created time.Time
}

type factors struct {
	mu         sync.Mutex
	challenges map[string]challenge
	pending    map[string]pending
}

func (f *factors) ask(a tenant.Account, next string, now time.Time) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.challenges == nil {
		f.challenges = map[string]challenge{}
	}
	for id, c := range f.challenges {
		if now.Sub(c.created) > challengeTTL {
			delete(f.challenges, id)
		}
	}
	id := webkit.Token()
	f.challenges[id] = challenge{account: a.ID, stamp: a.Stamp(), next: next, created: now}
	return id
}

// try counts an attempt before its code is checked: attempts sent
// together count too.
func (f *factors) try(id string, now time.Time) (challenge, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.challenges[id]
	if !ok || now.Sub(c.created) > challengeTTL || c.misses >= challengeMisses {
		delete(f.challenges, id)
		return challenge{}, false
	}
	c.misses++
	f.challenges[id] = c
	return c, true
}

func (f *factors) done(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.challenges, id)
}

// secret gives the one waiting to be confirmed, or draws it.
func (f *factors) secret(session string, now time.Time) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pending == nil {
		f.pending = map[string]pending{}
	}
	for id, p := range f.pending {
		if now.Sub(p.created) > pendingTTL {
			delete(f.pending, id)
		}
	}
	p, ok := f.pending[session]
	if !ok {
		p = pending{totp.NewSecret(), now}
		f.pending[session] = p
	}
	return p.secret
}

func (f *factors) forget(session string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.pending, session)
}

// canSeal: the key is shared with the console, which creates it. Without
// it, the second factor is not offered.
func (s *Server) canSeal() bool { return s.Box != nil && s.Box.Ready() == nil }

// --- signing in -----------------------------------------------------------------

func (s *Server) loginCode(w http.ResponseWriter, r *http.Request, set tenant.Settings) {
	id := r.PostFormValue("challenge")
	restart := func(text string) {
		s.bare(w, r, http.StatusUnauthorized, set, "login", barePage{Title: "Connexion", Next: "/", Error: m(text)})
	}
	retry := func(code int, text string) {
		s.bare(w, r, code, set, "code", barePage{Title: "Double authentification", Challenge: id, Error: m(text)})
	}
	if !s.logins.Allow(s.clientIP(r), s.Now()) {
		retry(http.StatusTooManyRequests, "Trop de tentatives. Réessayez dans une minute.")
		return
	}
	c, ok := s.factors.try(id, s.Now())
	if !ok {
		restart("Délai dépassé ou trop d'essais : reprenez depuis le mot de passe.")
		return
	}
	// Someone who has the password must not get endless attempts by
	// starting over.
	if !s.targets.Allow("2fa:"+c.account, s.Now()) {
		retry(http.StatusTooManyRequests, "Trop de tentatives. Réessayez dans une minute.")
		return
	}
	acc, err := s.Store.ClientByID(r.Context(), c.account)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, r, set, err)
		return
	}
	if err != nil || acc.Stamp() != c.stamp {
		s.factors.done(id)
		restart("Votre compte a changé entre-temps : reprenez depuis le mot de passe.")
		return
	}
	how, good, err := s.secondFactor(r.Context(), acc, r.PostFormValue("code"))
	if err != nil {
		s.fail(w, r, set, err)
		return
	}
	if !good {
		s.audit(r, acc.ID, "client.login", "client:"+acc.ID, store.StepFailed, "code de double authentification refusé, ip "+s.clientIP(r))
		s.refused(r, set, acc, tenant.LoginCode)
		retry(http.StatusUnauthorized, "Code incorrect ou déjà utilisé.")
		return
	}
	s.factors.done(id)
	sess := s.startAs(w, r, acc, "", "", byPassword+" et "+how, tenant.LoginCode)
	if how == byRecovery {
		s.sessions.setFlash(sess.id, &flash{Tone: "warn", Text: m("Un code de secours a servi. Il vous en reste %s : vous pouvez en créer d'autres dans Mon compte.", strconv.Itoa(len(acc.RecoveryCodes)-1))}, s.Now())
	}
	http.Redirect(w, r, c.next, http.StatusSeeOther)
}

const byRecovery = "code de secours" // as the audit log says it

// secondFactor accepts a code of the app or a recovery code, each once.
func (s *Server) secondFactor(ctx context.Context, a tenant.Account, code string) (how string, ok bool, err error) {
	if !a.HasTOTP() || strings.TrimSpace(code) == "" {
		return "", false, nil
	}
	digits := totp.Normalize(code)
	if len(digits) != totp.Digits {
		ok, err = s.Store.UseClientRecoveryCode(ctx, a.ID, store.HashRecoveryCode(code))
		return byRecovery, ok, err
	}
	if s.Box == nil {
		return "", false, errors.New("no key to open the second factor")
	}
	plain, err := s.Box.Open(a.TOTPSecret, a.TOTPContext())
	if err != nil { // recovery codes do not need the key
		s.Logf("portal: second factor of %s: %v (a recovery code still works; the console can remove it)", a.ID, err)
		return "", false, nil
	}
	step, ok := totp.Verify(plain, digits, s.Now())
	if !ok {
		return "", false, nil
	}
	ok, err = s.Store.UseClientTOTPStep(ctx, a.ID, step)
	return "code de l'application", ok, err
}

// --- in Mon compte ----------------------------------------------------------------

const factorURL = "/compte/2fa"

// owesFactor: the hoster asks for a second factor, and this session was
// opened by a password alone. Without the key it stays closed: a rule that
// lapses in silence is worse than a portal that says why.
func (s *Server) owesFactor(v *visit) bool {
	return v.set.SecondFactor && v.sess.provider == "" && !v.acc.HasTOTP()
}

// factorPath: what such a session may still open.
func factorPath(path string) bool {
	return path == factorURL || path == factorURL+"/nouveau" || path == factorURL+"/activer"
}

type factorData struct {
	Required bool
	QR       template.HTML
	Secret   string
	Error    msg
}

func (s *Server) showFactor(w http.ResponseWriter, r *http.Request, code int, v *visit, problem string) {
	secret := s.factors.secret(v.sess.id, s.Now())
	d := factorData{Required: v.set.SecondFactor, Secret: totp.Group(secret), Error: m(problem)}
	if c, err := qr.EncodeFirst(totp.URIs(s.brand(v.set), v.acc.Email, secret)...); err == nil {
		d.QR = template.HTML(c.SVG()) // drawn here, from fixed markup and digits
	}
	s.render(w, r, code, "twofactor", v, page{Title: "Double authentification", Nav: "account", Data: d})
}

// factorOpen: what a page to turn it on needs.
func (s *Server) factorOpen(w http.ResponseWriter, r *http.Request, v *visit) bool {
	if s.owesFactor(v) && !s.canSeal() {
		s.fail(w, r, v.set, errors.New("a second factor is required, but the key shared with the console cannot be read: see docs/PORTAL.md"))
		return false
	}
	if v.acc.HasTOTP() || v.acc.PasswordHash == "" || !s.canSeal() {
		http.Redirect(w, r, "/compte", http.StatusSeeOther)
		return false
	}
	return true
}

func (s *Server) factorPage(w http.ResponseWriter, r *http.Request, v *visit) {
	if s.factorOpen(w, r, v) {
		s.showFactor(w, r, http.StatusOK, v, "")
	}
}

func (s *Server) factorRedraw(w http.ResponseWriter, r *http.Request, v *visit) {
	s.factors.forget(v.sess.id)
	http.Redirect(w, r, "/compte/2fa", http.StatusSeeOther)
}

// confirm asks for the password again: "" when it is right.
func (s *Server) confirm(r *http.Request, v *visit) string {
	if !s.targets.Allow("pw:"+v.acc.ID, s.Now()) {
		return "Trop de tentatives. Réessayez dans une minute."
	}
	if !s.password(r.Context(), v.acc, r.PostFormValue("password")) {
		return "Mot de passe actuel incorrect"
	}
	return ""
}

func (s *Server) factorEnable(w http.ResponseWriter, r *http.Request, v *visit) {
	if !s.factorOpen(w, r, v) {
		return
	}
	if problem := s.confirm(r, v); problem != "" {
		s.showFactor(w, r, http.StatusUnprocessableEntity, v, problem)
		return
	}
	secret := s.factors.secret(v.sess.id, s.Now())
	step, ok := totp.Verify(secret, r.PostFormValue("code"), s.Now())
	if !ok {
		s.showFactor(w, r, http.StatusUnprocessableEntity, v, "Code refusé. Vérifiez l'heure de votre téléphone, puis tapez le code affiché maintenant.")
		return
	}
	sealed, err := s.Box.SealReady(secret, v.acc.TOTPContext())
	if err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	codes, hashes := store.NewRecoveryCodes(recoveryCount)
	since := s.Now().UTC().Truncate(time.Millisecond)
	err = s.audited(r, v.acc.ID, "client.2fa.on", "client:"+v.acc.ID, "", func(ctx context.Context) error {
		if err := s.Store.SetClientTOTP(ctx, v.acc.ID, sealed, &since, hashes); err != nil {
			return err
		}
		_, err := s.Store.UseClientTOTPStep(ctx, v.acc.ID, step) // this code opens nothing more
		return err
	})
	if err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	s.factors.forget(v.sess.id)
	v.acc.TOTPSince = &since
	s.restamp(r, v)
	s.redirect(w, r, v, "/compte", &flash{Tone: "ok", Secret: strings.Join(codes, "  "),
		Text: m("Double authentification activée, vos autres sessions sont fermées. Voici vos codes de secours, affichés une seule fois : gardez-les ailleurs que sur votre téléphone, chacun sert une fois.")})
}

// restamp keeps this session open through a change that ends the others.
func (s *Server) restamp(r *http.Request, v *visit) {
	s.keep(r, v.sess.id, func(x *session) { x.stamp = v.acc.Stamp() })
	// Taking the change back must not open them again.
	ctx, cancel := detached(r)
	defer cancel()
	current := tenant.Hash(v.sess.id)
	if err := s.sessions.close(ctx, v.acc.ID, func(x tenant.Session) bool { return x.Hash != current }); err != nil {
		s.Logf("portal: session: %v", err)
	}
	s.dropOtherDevices(r, v)
	s.keepPasskey(r, v)
}

// proven asks for the password and a code before the second factor is
// changed. It answers when one is wrong.
func (s *Server) proven(w http.ResponseWriter, r *http.Request, v *visit) bool {
	if !v.acc.HasTOTP() {
		http.Redirect(w, r, "/compte", http.StatusSeeOther)
		return false
	}
	if problem := s.confirm(r, v); problem != "" {
		s.showAccount(w, r, http.StatusUnprocessableEntity, v, errors.New(problem))
		return false
	}
	_, ok, err := s.secondFactor(r.Context(), v.acc, r.PostFormValue("code"))
	if err != nil {
		s.fail(w, r, v.set, err)
		return false
	}
	if !ok {
		s.showAccount(w, r, http.StatusUnprocessableEntity, v, errors.New("Code incorrect ou déjà utilisé."))
	}
	return ok
}

func (s *Server) factorCodes(w http.ResponseWriter, r *http.Request, v *visit) {
	if !s.proven(w, r, v) {
		return
	}
	codes, hashes := store.NewRecoveryCodes(recoveryCount)
	err := s.audited(r, v.acc.ID, "client.2fa.codes", "client:"+v.acc.ID, "", func(ctx context.Context) error {
		return s.Store.SetClientRecoveryCodes(ctx, v.acc.ID, hashes)
	})
	if err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	s.redirect(w, r, v, "/compte", &flash{Tone: "ok", Secret: strings.Join(codes, "  "),
		Text: m("Voici vos nouveaux codes de secours, affichés une seule fois. Les anciens ne servent plus.")})
}

func (s *Server) factorDisable(w http.ResponseWriter, r *http.Request, v *visit) {
	if v.set.SecondFactor {
		s.showAccount(w, r, http.StatusForbidden, v, errors.New("La double authentification est obligatoire sur cet espace."))
		return
	}
	if !s.proven(w, r, v) {
		return
	}
	err := s.audited(r, v.acc.ID, "client.2fa.off", "client:"+v.acc.ID, "par le client", func(ctx context.Context) error {
		return s.Store.SetClientTOTP(ctx, v.acc.ID, "", nil, nil)
	})
	if err == nil {
		v.acc.TOTPSince = nil
		s.restamp(r, v)
	}
	s.after(w, r, v, "/compte", m("Double authentification retirée, vos autres sessions sont fermées. Votre mot de passe suffit de nouveau pour entrer."), err)
}
