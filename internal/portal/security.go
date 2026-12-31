package portal

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// The page Sécurité: where an account is open, and who came or tried. It is
// off until the hoster turns it on, and nothing is written down before.

const securityKey = "security"

// loginOf describes a sign-in being made.
func (s *Server) loginOf(r *http.Request, how, provider string) tenant.Login {
	return tenant.Login{At: s.Now().UTC().Truncate(time.Millisecond), How: how, Provider: provider, IP: s.clientIP(r), Device: tenant.Device(r.UserAgent())}
}

// remember keeps a sign-in for the page, and writes to the customer who
// asked for it when the device is new. A failure never stops the sign-in.
func (s *Server) remember(r *http.Request, set tenant.Settings, a tenant.Account, l tenant.Login) {
	ctx, cancel := detached(r)
	defer cancel()
	if err := s.Store.AddClientLogin(ctx, a.ID, l); err != nil {
		s.Logf("portal: sign-in not kept: %v", err)
	}
	if l.Refused || !a.NewDevice(l) {
		return
	}
	s.pushSignIn(set, a, l)
	if !s.mails(set) || !slices.Contains(a.MailKinds, tenant.MailSecurity) {
		return
	}
	device := cmp.Or(l.Device, s.say(a.MailLang, m("Appareil inconnu")))
	letter := set.Letter(tenant.LetterSignIn, a.MailLang, s.brand(set), map[string]string{"appareil": device, "ip": l.IP, "date": l.At.In(s.Loc).Format("02/01/2006 15:04 MST"), "lien": set.PublicURL + "/securite"})
	s.post("new device", func(ctx context.Context) error {
		return set.Mail.Send(ctx, s.Box, s.brand(set), a.Email, letter, s.Now())
	})
}

// refused keeps an attempt on an account that exists.
func (s *Server) refused(r *http.Request, set tenant.Settings, a tenant.Account, how string) {
	if !set.Security {
		return
	}
	l := s.loginOf(r, how, "")
	l.Refused = true
	s.remember(r, set, a, l)
}

type sessionRow struct {
	tenant.Session
	ID, How string
	Current bool
}

type loginRow struct {
	tenant.Login
	How string
}

type securityData struct {
	Sessions        []sessionRow
	Logins, Refused []loginRow // newest first
	Password        bool
	Factor          bool
	Passkeys        int // that open the account by themselves
}

// rowID names a session in a page, without what the database finds it by.
func rowID(hash string) string { return tenant.Hash("row|" + hash)[:32] }

// how says how someone came in. The name of a provider is written by the
// hoster, and stays as it is.
func (s *Server) how(r *http.Request, set tenant.Settings, how, provider string) string {
	lang := s.langOf(r)
	switch how {
	case tenant.LoginPassword:
		return s.say(lang, m("Mot de passe"))
	case tenant.LoginCode:
		return s.say(lang, m("Mot de passe et code"))
	case tenant.LoginPasskey:
		return s.say(lang, m("Face ID, empreinte ou code du téléphone"))
	}
	for _, p := range set.Providers {
		if p.Key() == provider {
			return p.Label
		}
	}
	return s.say(lang, m("Connexion externe"))
}

func (s *Server) security(w http.ResponseWriter, r *http.Request, v *visit) {
	if !v.set.Security {
		s.after(w, r, v, "", msg{}, store.ErrNotFound)
		return
	}
	open, err := s.sessions.of(r.Context(), v.set, v.acc, s.Now())
	if err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	d := securityData{Password: v.acc.PasswordHash != "", Factor: v.acc.HasTOTP()}
	if v.set.App {
		d.Passkeys = len(v.acc.Passkeys)
	}
	current := tenant.Hash(v.sess.id)
	for _, x := range open {
		how := tenant.LoginPassword
		if x.Provider != "" {
			how = tenant.LoginExternal
		}
		if x.How == tenant.LoginPasskey {
			how = x.How
		}
		d.Sessions = append(d.Sessions, sessionRow{x, rowID(x.Hash), s.how(r, v.set, how, x.Provider), x.Hash == current})
	}
	slices.SortStableFunc(d.Sessions, func(a, b sessionRow) int {
		if a.Current {
			return -1
		}
		if b.Current {
			return 1
		}
		return 0
	})
	rows := func(list []tenant.Login) (out []loginRow) {
		for _, l := range slices.Backward(list) {
			if s.Now().Sub(l.At) < tenant.LoginTTL {
				out = append(out, loginRow{l, s.how(r, v.set, l.How, l.Provider)})
			}
		}
		return out
	}
	d.Logins, d.Refused = rows(v.acc.Logins), rows(v.acc.RefusedLogins)
	s.render(w, r, http.StatusOK, "security", v, page{Title: "Sécurité", Desc: "Où votre compte est ouvert, et qui s'y est connecté.", Nav: securityKey, Data: d})
}

// sessionEnd closes one session of the account, or all the others.
func (s *Server) sessionEnd(w http.ResponseWriter, r *http.Request, v *visit) {
	id := r.PostFormValue("session")
	if !v.set.Security || id == "" && r.PostFormValue("others") == "" {
		s.after(w, r, v, "", msg{}, store.ErrNotFound)
		return
	}
	current := tenant.Hash(v.sess.id)
	done, detail := m("Session fermée."), "une session"
	which := func(x tenant.Session) bool { return x.Hash != current && rowID(x.Hash) == id }
	if id == "" {
		done, detail = m("Vos autres sessions sont fermées."), "toutes les autres sessions"
		which = func(x tenant.Session) bool { return x.Hash != current }
	}
	err := s.audited(r, v.acc.ID, "client.session.end", "client:"+v.acc.ID, detail, func(ctx context.Context) error {
		if err := s.sessions.close(ctx, v.acc.ID, which); err != nil || id != "" {
			return err
		}
		return s.dropPasskeys(ctx, v.acc, passkeyOf(r, v.acc.ID)) // they would open again by themselves
	})
	s.after(w, r, v, "/securite", done, err)
}

// list gives every session kept for an account, those over included.
func (ss *sessions) list(ctx context.Context, account string) ([]tenant.Session, error) {
	out, err := ss.store.ClientSessions(ctx, account)
	if err != nil && !errors.Is(err, tenant.ErrNoSessions) {
		return nil, err
	}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	for _, s := range ss.m {
		if s.account == account {
			out = append(out, s.record())
		}
	}
	return out, nil
}

// of lists the sessions that still open an account, the last seen first.
func (ss *sessions) of(ctx context.Context, set tenant.Settings, a tenant.Account, now time.Time) ([]tenant.Session, error) {
	list, err := ss.list(ctx, a.ID)
	list = slices.DeleteFunc(list, func(x tenant.Session) bool {
		return !now.Before(x.Expires) || x.Stamp != a.Stamp() || x.Provider != "" && !stillVouched(set, a, x.Provider, x.Created, now)
	})
	slices.SortFunc(list, func(a, b tenant.Session) int { return b.Seen.Compare(a.Seen) })
	return list, err
}

// close ends the sessions of an account that which picks.
func (ss *sessions) close(ctx context.Context, account string, which func(tenant.Session) bool) error {
	list, err := ss.list(ctx, account)
	if err != nil {
		return err
	}
	ss.mu.Lock()
	for id, s := range ss.m {
		if s.account == account && which(s.record()) {
			delete(ss.m, id)
			delete(ss.flashes, id)
		}
	}
	ss.mu.Unlock()
	for _, x := range list {
		if which(x) {
			if err := ss.store.DeleteClientSession(ctx, x.Hash); err != nil && !errors.Is(err, tenant.ErrNoSessions) {
				return err
			}
		}
	}
	return nil
}
