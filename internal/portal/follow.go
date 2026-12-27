package portal

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/tenant"
)

// What a provider goes on deciding once an account is linked to it: the name
// and the address, who may still come in, and for how long.

// stillVouched reports whether the external sign-in that opened a session
// still stands for it.
func stillVouched(set tenant.Settings, acc tenant.Account, provider string, created, now time.Time) bool {
	p, ok := set.ProviderByKey(provider)
	return ok && hasProvider(acc, provider) && p.Keeps(created, now)
}

// follow brings the name and the address up to date with a provider that
// Provider.Follow trusts for it. id.Email is empty when it is not verified.
// The address only moves when it was the one of this sign-in: someone may
// have linked a personal one to the account of their company. It never fails:
// the sign-in is good, whatever happens here.
func (s *Server) follow(r *http.Request, p tenant.Provider, acc tenant.Account, id tenant.Identity, fullName string) tenant.Account {
	if !p.Follow {
		return acc
	}
	name, email, was := acc.Name, acc.Email, ""
	if n, err := tenant.CleanName(fullName); err == nil {
		name = n
	}
	for _, i := range acc.Identities {
		if i.Provider == id.Provider && i.Subject == id.Subject {
			was = i.Email
		}
	}
	to, err := tenant.CleanEmail(id.Email)
	if err != nil {
		id.Email = was // unknown or not verified: nothing learnt
	} else {
		id.Email = to
		if strings.EqualFold(was, acc.Email) {
			email = to
		}
	}
	if name == acc.Name && email == acc.Email && id.Email == was {
		return acc
	}
	save := func(name, email string, id tenant.Identity) error {
		what := "repris de " + p.ID
		if email != acc.Email {
			what += ", nouvelle adresse"
		}
		return s.audited(r, acc.ID, "client.follow", "client:"+acc.ID, what, func(ctx context.Context) error {
			return s.Store.FollowClientIdentity(ctx, acc.ID, name, email, id)
		})
	}
	err = save(name, email, id)
	if errors.Is(err, tenant.ErrEmailTaken) {
		s.Logf("portal: %s gives account %s an address that another one has: address not changed", p.ID, acc.ID)
		if name == acc.Name {
			return acc
		}
		email, id.Email = acc.Email, was // was: tried again next time
		err = save(name, email, id)
	}
	if err != nil {
		s.Logf("portal: account %s not brought up to date: %v", acc.ID, err)
		return acc
	}
	acc.Name, acc.Email = name, email
	return acc
}

// outsider answers someone the provider knows but does not put in the group
// asked. The sessions it had opened for them end.
func (s *Server) outsider(w http.ResponseWriter, r *http.Request, set tenant.Settings, p tenant.Provider, acc tenant.Account) {
	who := "inconnu"
	if acc.ID != "" {
		who = acc.ID
		ctx, cancel := detached(r)
		defer cancel()
		if err := s.sessions.end(ctx, tenant.SessionEnd{Provider: p.Key(), Account: acc.ID}); err != nil {
			s.fail(w, r, set, err)
			return
		}
		for _, k := range acc.Passkeys {
			if k.Provider == p.Key() {
				if err := s.Store.RemoveClientPasskey(ctx, acc.ID, k.ID); err != nil {
					s.fail(w, r, set, err)
					return
				}
			}
		}
	}
	s.Logf("portal: %s refused %s: not in the group asked", p.ID, who)
	s.message(w, r, set, http.StatusForbidden, "Accès non autorisé", "Votre compte existe chez ce fournisseur, mais il n'a pas le droit d'ouvrir cet espace client. Demandez-le à la personne qui gère vos accès.")
}
