package portal

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/webkit"
)

// Sign-in from the hoster's own site, for a site that is no OpenID Connect
// provider (docs/PORTAL.md):
//
//  1. the portal sends the browser to the site with a state, also kept in
//     a cookie;
//  2. the site knows who is signed in. Its server, not the browser, gives
//     the state and the customer number to siteTicket, with a shared key,
//     and gets a link valid once, for a minute;
//  3. the browser follows the link. Without the cookie of step 1 it opens
//     nothing: a link sent to someone else is useless, and nobody can be
//     signed in to the account of another without knowing.

const (
	ticketTTL      = time.Minute
	maxTicketBytes = 4 << 10
)

// ticket is what the site said about the visitor of a flow.
type ticket struct {
	hash        string // of the code in the link
	id          string // customer number
	email, name string
	at          time.Time
}

// give adds a ticket to a flow, once.
func (fs *flows) give(state, provider string, t ticket) bool {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	f, ok := fs.m[state]
	if !ok || f.provider != provider || f.ticket != nil || t.at.Sub(f.created) > flowTTL {
		return false
	}
	f.ticket = &t
	fs.m[state] = f
	return true
}

var customerNumber = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// siteTicket answers the server of the site, in JSON.
func (s *Server) siteTicket(w http.ResponseWriter, r *http.Request) {
	set, err := s.Store.PortalSettings(r.Context())
	if err != nil {
		s.Logf("portal: %s: %v", r.Pattern, err)
		refuse(w, http.StatusServiceUnavailable, "unavailable", "try again later")
		return
	}
	if !set.Open {
		refuse(w, http.StatusServiceUnavailable, "closed", "the portal is closed")
		return
	}
	// The same answer without such a site and with a wrong key.
	p, ok := set.Provider(r.PathValue("provider"))
	key := ""
	if ok = ok && p.Kind == tenant.KindSite && s.Box != nil; ok {
		if key, err = s.Box.Open(p.SealedSecret, p.SecretContext()); err != nil {
			s.Logf("portal: key of %s: %v", p.ID, err)
		}
	}
	given, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if key == "" || subtle.ConstantTimeCompare([]byte(tenant.Hash(given)), []byte(tenant.Hash(key))) != 1 {
		w.Header().Set("WWW-Authenticate", `Bearer realm="Cairn"`)
		refuse(w, http.StatusUnauthorized, "unauthorized", "unknown site or wrong key")
		return
	}
	var in struct {
		State         string `json:"state"`
		CustomerID    string `json:"customer_id"`
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
		Name          string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxTicketBytes)).Decode(&in); err != nil {
		refuse(w, http.StatusBadRequest, "invalid", "send a JSON object; customer_id is a string")
		return
	}
	email, err := tenant.CleanEmail(in.Email)
	if err != nil || !customerNumber.MatchString(in.CustomerID) {
		refuse(w, http.StatusUnprocessableEntity, "invalid", "customer_id and email are required")
		return
	}
	if !in.EmailVerified {
		refuse(w, http.StatusForbidden, "email_not_verified", "the customer must confirm their address first")
		return
	}
	code := webkit.Token()
	if !s.flows.give(in.State, p.ID, ticket{hash: tenant.Hash(code), id: in.CustomerID, email: email, name: in.Name, at: s.Now()}) {
		refuse(w, http.StatusConflict, "state", "unknown, expired or used state: start again from the portal")
		return
	}
	write(w, http.StatusOK, map[string]string{"url": set.CallbackURL(p.ID) + "?" + url.Values{"state": {in.State}, "code": {code}}.Encode()})
}

// siteReturn ends a sign-in. externalReturn has checked the cookie and
// taken the flow.
func (s *Server) siteReturn(w http.ResponseWriter, r *http.Request, set tenant.Settings, p tenant.Provider, f flow, code string) {
	t := f.ticket
	if t == nil || subtle.ConstantTimeCompare([]byte(tenant.Hash(code)), []byte(t.hash)) != 1 || s.Now().Sub(t.at) > ticketTTL {
		s.message(w, r, set, http.StatusBadRequest, "Connexion interrompue", "Recommencez depuis la page de connexion.")
		return
	}
	customer := p.Billing + ":" + t.id
	id := tenant.Identity{Provider: p.Key(), Subject: t.id, Email: t.email, Since: s.Now().UTC().Truncate(time.Millisecond)}
	acc, err := s.Store.ClientByIdentity(r.Context(), id.Provider, id.Subject)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, r, set, err)
		return
	}
	linked := err == nil
	ix, err := s.index(r.Context(), customer)
	if err != nil {
		s.fail(w, r, set, err)
		return
	}
	known := ix.HasCustomer(customer)
	own := func(acc tenant.Account) error {
		if !known {
			return nil
		}
		return s.ownAccess(r, acc, customer, p, id.Since)
	}
	switch {
	case f.link != "":
		s.finishLink(w, r, set, p, f, id, own)
	case f.invite != "":
		s.finishInvite(w, r, set, p, f, id, t.name, acc, linked)
	case linked:
		if err := own(acc); err != nil {
			s.fail(w, r, set, err)
			return
		}
		s.start(w, r, s.follow(r, p, acc, id, t.name), &p, "")
		http.Redirect(w, r, f.next, http.StatusSeeOther)
	case !known:
		s.message(w, r, set, http.StatusForbidden, "Compte pas encore prêt", "Votre compte client n'est pas encore connu ici. S'il est récent, réessayez dans une heure. Sinon, contactez-nous.")
	default:
		s.siteWelcome(w, r, set, p, f, id, t, customer)
	}
}

// siteWelcome never takes over an account that has the same address: it may
// open the services of others, as a collaborator.
func (s *Server) siteWelcome(w http.ResponseWriter, r *http.Request, set tenant.Settings, p tenant.Provider, f flow, id tenant.Identity, t *ticket, customer string) {
	const title, text = "Compte à lier", "Un compte existe déjà ici avec votre adresse. Connectez-vous une fois avec son mot de passe, puis liez cette connexion dans Mon compte."
	acc, err := s.Store.ClientByEmail(r.Context(), t.email)
	if err == nil {
		switch { // only a way in that this account has
		case acc.PasswordHash != "":
			s.message(w, r, set, http.StatusForbidden, title, text)
		case slices.ContainsFunc(acc.Identities, func(i tenant.Identity) bool { return set.Offers(i.Provider) }):
			s.message(w, r, set, http.StatusForbidden, title, "Un compte existe déjà ici avec votre adresse. Connectez-vous comme d'habitude depuis la page de connexion, puis liez cette connexion dans Mon compte.")
		default:
			s.message(w, r, set, http.StatusForbidden, title, "Un compte existe déjà ici avec votre adresse, mais il n'est plus lié à cette connexion. Contactez-nous : nous vous redonnerons l'accès.")
		}
		return
	}
	if !errors.Is(err, store.ErrNotFound) {
		s.fail(w, r, set, err)
		return
	}
	s.welcome(w, r, set, p, f, id, t.name, t.email, customer, title, text)
}

// ownAccess gives an account the customer it proved to be, unless it had
// that access before: one the hoster removed does not come back.
func (s *Server) ownAccess(r *http.Request, acc tenant.Account, customer string, p tenant.Provider, now time.Time) error {
	list, err := s.Store.AccessesOfClient(r.Context(), acc.ID)
	if err != nil || slices.ContainsFunc(list, func(a tenant.Access) bool { return a.Customer == customer }) {
		return err
	}
	return s.audited(r, acc.ID, "client.join", customer, "client reconnu par "+p.ID, func(ctx context.Context) error {
		return s.Store.CreateClientAccess(ctx, ownerAccess(acc.ID, customer, p, now))
	})
}
