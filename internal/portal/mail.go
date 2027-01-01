package portal

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// E-mails to customers: a forgotten password, the invitation of a
// collaborator, and what is new when they asked for it. All of it is off
// until the hoster sets a mail server in the console.

const (
	resetTTL      = time.Hour
	resetContext  = "portal-reset"
	maxRemembered = 300 // notifications remembered as sent, per account
	mailEvery     = 5 * time.Minute
)

func (s *Server) mails(set tenant.Settings) bool { return set.Mail != nil && s.canSeal() }

// post sends in the background: how long it takes must not tell whether
// an account exists. When too many wait, the message is dropped.
func (s *Server) post(what string, job func(ctx context.Context) error) {
	select {
	case s.posting <- struct{}{}:
	default:
		s.Logf("portal: %s: too many e-mails are waiting, this one is not sent", what)
		return
	}
	go func() {
		defer func() { <-s.posting }()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := job(ctx); err != nil {
			s.Logf("portal: %s: %v", what, err)
		}
	}()
}

// --- forgotten password -----------------------------------------------------------

func (s *Server) forgotPage(w http.ResponseWriter, r *http.Request, set tenant.Settings) {
	if !s.mails(set) {
		s.message(w, r, set, http.StatusNotFound, "Page introuvable", "Cette page n'existe pas.")
		return
	}
	s.bare(w, r, http.StatusOK, set, "forgot", barePage{Title: "Mot de passe oublié"})
}

// forgot answers the same thing whatever the address.
func (s *Server) forgot(w http.ResponseWriter, r *http.Request, set tenant.Settings) {
	if !s.mails(set) {
		s.message(w, r, set, http.StatusNotFound, "Page introuvable", "Cette page n'existe pas.")
		return
	}
	email, err := tenant.CleanEmail(r.PostFormValue("email"))
	if err != nil {
		s.bare(w, r, http.StatusUnprocessableEntity, set, "forgot", barePage{Title: "Mot de passe oublié", Email: r.PostFormValue("email"), Error: m(err.Error())})
		return
	}
	if !s.logins.Allow(s.clientIP(r), s.Now()) {
		s.bare(w, r, http.StatusTooManyRequests, set, "forgot", barePage{Title: "Mot de passe oublié", Email: email, Error: m("Trop de tentatives. Réessayez dans une minute.")})
		return
	}
	if s.resets.Allow(tenant.Hash(email), s.Now()) { // nobody's mailbox gets flooded from here
		lang := s.langOf(r)
		s.post("forgotten password", func(ctx context.Context) error { return s.sendReset(ctx, r, set, lang, email) })
	}
	s.message(w, r, set, http.StatusOK, "Regardez vos e-mails", "Si un compte existe avec cette adresse, un message vient de lui être envoyé. Pensez à regarder dans les indésirables.")
}

func (s *Server) sendReset(ctx context.Context, r *http.Request, set tenant.Settings, lang, email string) error {
	acc, err := s.Store.ClientByEmail(ctx, email)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	letter := set.Letter(tenant.LetterExternal, lang, s.brand(set), map[string]string{"lien": set.PublicURL + "/connexion"})
	if acc.PasswordHash != "" {
		key, err := s.resetKey(acc)
		if err != nil {
			return err
		}
		letter = set.Letter(tenant.LetterReset, lang, s.brand(set), map[string]string{"lien": set.PublicURL + "/nouveau-mot-de-passe/" + key})
	}
	step := store.StepDone
	if err = set.Mail.Send(ctx, s.Box, s.brand(set), acc.Email, letter, s.Now()); err != nil {
		step = store.StepFailed
	}
	s.audit(r, acc.ID, "client.reset", "client:"+acc.ID, step, "lien demandé, ip "+s.clientIP(r))
	return err
}

var (
	toURL   = strings.NewReplacer("+", "-", "/", "_", "=", "")
	fromURL = strings.NewReplacer("-", "+", "_", "/")
)

const sealedPrefix = "v1:"

// resetKey is the secret of a link: the account, its state and an end,
// sealed. Nothing is stored. It works once, since a new password changes
// the state of the account.
func (s *Server) resetKey(a tenant.Account) (string, error) {
	sealed, err := s.Box.SealReady(strings.Join([]string{a.ID, a.Stamp(), strconv.FormatInt(s.Now().Add(resetTTL).Unix(), 10)}, "|"), resetContext)
	return toURL.Replace(strings.TrimPrefix(sealed, sealedPrefix)), err
}

// resetting finds the account of a link, or answers.
func (s *Server) resetting(w http.ResponseWriter, r *http.Request, set tenant.Settings) (tenant.Account, bool) {
	gone := func() (tenant.Account, bool) {
		s.message(w, r, set, http.StatusNotFound, "Lien périmé", "Ce lien a déjà servi ou a plus d'une heure. Demandez-en un nouveau depuis la page de connexion.")
		return tenant.Account{}, false
	}
	if !s.canSeal() {
		return gone()
	}
	key := fromURL.Replace(r.PathValue("key"))
	key += strings.Repeat("=", (4-len(key)%4)%4)
	plain, err := s.Box.Open(sealedPrefix+key, resetContext)
	part := strings.Split(plain, "|")
	if err != nil || len(part) != 3 {
		return gone()
	}
	end, err := strconv.ParseInt(part[2], 10, 64)
	if err != nil || s.Now().Unix() >= end {
		return gone()
	}
	acc, err := s.Store.ClientByID(r.Context(), part[0])
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, r, set, err)
		return acc, false
	}
	if err != nil || acc.Stamp() != part[1] {
		return gone()
	}
	return acc, true
}

func (s *Server) resetPage(w http.ResponseWriter, r *http.Request, set tenant.Settings) {
	if acc, ok := s.resetting(w, r, set); ok {
		s.bare(w, r, http.StatusOK, set, "reset", barePage{Title: "Nouveau mot de passe", Email: acc.Email})
	}
}

// reset does not sign in: the second factor, if any, is still asked for.
func (s *Server) reset(w http.ResponseWriter, r *http.Request, set tenant.Settings) {
	if !s.logins.Allow(s.clientIP(r), s.Now()) { // each try hashes a password
		s.message(w, r, set, http.StatusTooManyRequests, "Nouveau mot de passe", "Trop de tentatives. Réessayez dans une minute.")
		return
	}
	acc, ok := s.resetting(w, r, set)
	if !ok {
		return
	}
	hash, err := s.newPassword(r)
	if err != nil {
		s.bare(w, r, http.StatusUnprocessableEntity, set, "reset", barePage{Title: "Nouveau mot de passe", Email: acc.Email, Error: m(err.Error())})
		return
	}
	err = s.audited(r, acc.ID, "client.password", "client:"+acc.ID, "par un lien reçu par e-mail", func(ctx context.Context) error {
		return s.Store.SetClientPassword(ctx, acc.ID, hash)
	})
	if err != nil {
		s.fail(w, r, set, err)
		return
	}
	s.message(w, r, set, http.StatusOK, "Mot de passe enregistré", "Connectez-vous avec votre nouveau mot de passe. Vos sessions ouvertes sont fermées.")
}

// --- what is new --------------------------------------------------------------------

// mailKind sorts a notification under what a customer chooses.
func mailKind(n notice) string {
	switch {
	case strings.HasPrefix(n.Kind, "service."):
		return tenant.MailServices
	case strings.HasPrefix(n.Kind, "backup."):
		return tenant.MailBackups
	case strings.HasPrefix(n.Kind, "ticket."):
		return "" // the system that holds it writes already
	case strings.HasPrefix(n.Kind, "usage."):
		return tenant.MailUsage
	case n.Kind == handoverNotice, n.Kind == requestNotice:
		return tenant.MailRequests
	case n.Kind == extensionNotice:
		return tenant.MailPages
	}
	return tenant.MailNews
}

// everything lists the notifications of all the customers an account may
// open, once each. A customer who cannot be read does not silence the
// others. ok is false when none could be.
func (s *Server) everything(ctx context.Context, set tenant.Settings, acc tenant.Account) (out []notice, ok bool, err error) {
	v := &visit{set: set, acc: acc}
	accesses, err := tenant.ValidAccesses(ctx, s.Store, acc.ID, s.Now())
	if err != nil || len(accesses) == 0 {
		return nil, false, err
	}
	for _, a := range accesses {
		v.sess.access, v.view, v.spaces = a.ID, nil, nil
		if err := s.load(ctx, v); err != nil {
			return nil, false, err
		}
		if v.view == nil {
			continue
		}
		ok = true
		list, err := s.notices(ctx, v)
		if err != nil {
			return nil, false, err
		}
		for _, n := range list {
			i := slices.IndexFunc(out, func(o notice) bool { return o.Key == n.Key })
			if i < 0 {
				out = append(out, n)
				continue
			}
			// The same incident, for the services of another customer.
			if len(out[i].Services) == 0 {
				out[i].URL = n.URL
			}
			out[i].Services = slices.Concat(out[i].Services, n.Services)
		}
	}
	return out, ok, nil
}

func (s *Server) mailChoice(w http.ResponseWriter, r *http.Request, v *visit) {
	kinds := tenant.CleanMailKinds(r.PostForm["kind"])
	if slices.Contains(v.acc.MailKinds, tenant.MailPages) && !slices.Contains(kinds, tenant.MailPages) && !s.offers(r.Context(), v, tenant.MailPages) {
		kinds = append(kinds, tenant.MailPages) // it was not asked: the pages may come back
	}
	list, _, err := s.everything(r.Context(), v.set, v.acc)
	if err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	// What they can read here already is not news.
	err = s.audited(r, v.acc.ID, "client.mail", "client:"+v.acc.ID, strings.Join(kinds, ","), func(ctx context.Context) error {
		return s.Store.SetClientMail(ctx, v.acc.ID, kinds, s.langOf(r), remembered(v.acc.MailedKeys, list, list))
	})
	s.after(w, r, v, "/compte", m("Choix enregistré."), err)
}

// remembered adds what is told now to what was told before. The oldest go
// first once there are too many, but never one that still shows: it would be
// told again and again.
func remembered(old []string, shown, told []notice) []string {
	out := slices.Clone(old)
	for _, n := range told {
		if !slices.Contains(out, n.Key) {
			out = append(out, n.Key)
		}
	}
	extra := len(out) - maxRemembered
	if extra <= 0 {
		return out
	}
	live := make(map[string]bool, len(shown))
	for _, n := range shown {
		live[n.Key] = true
	}
	return slices.DeleteFunc(out, func(k string) bool {
		if extra > 0 && !live[k] {
			extra--
			return true
		}
		return false
	})
}

// MailNews writes to the customers who asked for it about what is new
// since the last time.
func (s *Server) MailNews(ctx context.Context) error {
	set, err := s.Store.PortalSettings(ctx)
	if err != nil || !set.Open || !s.mails(set) {
		return err
	}
	set = set.With(s.Defaults)
	list, err := s.Store.ClientsToMail(ctx)
	if err != nil {
		return err
	}
	var failed error
	for _, acc := range list {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.mailNewsTo(ctx, set, acc); err != nil {
			failed = err // the others still get theirs
		}
	}
	return failed
}

func (s *Server) mailNewsTo(ctx context.Context, set tenant.Settings, acc tenant.Account) error {
	all, ok, err := s.everything(ctx, set, acc)
	if err != nil || !ok {
		return err
	}
	var news []notice
	var lines []string
	for _, n := range all {
		wanted := slices.Contains(acc.MailKinds, mailKind(n)) || len(n.Services) > 0 && slices.Contains(acc.MailKinds, tenant.MailIncidents) ||
			n.Kind == handoverNotice && slices.Contains(acc.MailKinds, tenant.MailNews) // as before MailRequests
		if !wanted || slices.Contains(acc.MailedKeys, n.Key) {
			continue
		}
		line := s.say(acc.MailLang, n.Text)
		if len(n.Services) > 0 {
			line = s.say(acc.MailLang, m("%s (vos services concernés : %s)", line, serviceNames(n.Services)))
		}
		news, lines = append(news, n), append(lines, line)
	}
	if len(news) == 0 {
		return nil
	}
	// Written down first: a message lost is better than one sent again
	// every few minutes because this could not be saved.
	if err := s.Store.SetClientMailed(ctx, acc.ID, remembered(acc.MailedKeys, all, news)); err != nil {
		return err
	}
	letter := set.Letter(tenant.LetterNews, acc.MailLang, s.brand(set), map[string]string{"lien": set.PublicURL + "/notifications", "compte": set.PublicURL + "/compte"}, lines...)
	err = set.Mail.Send(ctx, s.Box, s.brand(set), acc.Email, letter, s.Now())
	if err != nil { // not sent: next time
		back, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		return errors.Join(err, s.Store.SetClientMailed(back, acc.ID, acc.MailedKeys))
	}
	return nil
}

// Run sends what is new and forgets old sign-ins until ctx ends.
func (s *Server) Run(ctx context.Context) {
	tick := time.NewTicker(mailEvery)
	defer tick.Stop()
	last, lastPush, forgot := "", "", time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if now := s.Now(); now.Sub(forgot) >= time.Hour {
			forgot = now
			if err := s.Store.ForgetClientLogins(ctx, now.Add(-tenant.LoginTTL)); err != nil && ctx.Err() == nil {
				s.Logf("portal: old sign-ins: %v", err)
			}
		}
		if err := s.WatchUsage(ctx); err != nil && ctx.Err() == nil {
			s.Logf("portal: consumption: %v", err)
		}
		text := ""
		if err := s.MailNews(ctx); err != nil && ctx.Err() == nil {
			text = err.Error()
		}
		if text != "" && text != last { // a server that is down says so once
			s.Logf("portal: e-mails: %s", text)
		}
		last = text
		text = ""
		if err := s.PushNews(ctx); err != nil && ctx.Err() == nil {
			text = err.Error()
		}
		if text != "" && text != lastPush {
			s.Logf("portal: notifications: %s", text)
		}
		lastPush = text
	}
}
