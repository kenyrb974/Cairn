package web

import (
	"context"
	"net/http"
	"strings"

	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// Sign-in providers described by an extension, for the customers only: the
// team signs in with a password or OpenID Connect. The administrator chooses
// one, sees where it leads and gives the client secret; Cairn keeps a copy.

type identityOffer struct {
	extension.Identity
	From, FromName string
	Short          string // proposed short name
	Verified       bool   // it may say that an address was checked
}

func (s *Server) identityOffers(ctx context.Context, lang string) ([]identityOffer, error) {
	es, ok := s.Store.(store.ExtensionStore)
	if !ok {
		return nil, nil
	}
	list, err := es.Extensions(ctx)
	if err != nil {
		return nil, err
	}
	var out []identityOffer
	for _, e := range list {
		m, err := extension.ManifestOf(e, e.Version)
		if err != nil || !e.Enabled || e.RevokedAt != nil {
			continue
		}
		m = m.In(lang)
		for _, i := range m.Identity {
			out = append(out, identityOffer{Identity: i, From: e.ID, FromName: m.Name, Short: strings.ReplaceAll(i.ID, "_", "-"),
				Verified: i.OAuth == nil || i.OAuth.Verified != ""})
		}
	}
	return out, nil
}

// fromOffer completes the provider of a form with what an extension
// describes. The text is the problem, "" without one.
func (s *Server) fromOffer(r *http.Request, p *tenant.Provider) (string, error) {
	offers, err := s.identityOffers(r.Context(), s.langOf(r))
	if err != nil {
		return "", err
	}
	for _, o := range offers {
		if o.From != r.PostFormValue("extension") || o.ID != r.PostFormValue("provider") {
			continue
		}
		full, err := o.At(r.PostFormValue("base"))
		if err != nil {
			return err.Error(), nil
		}
		p.Issuer, p.OAuth = full.Issuer, full.OAuth
		if p.OAuth != nil {
			p.Issuer = p.OAuth.Issuer()
		}
		p.MatchEmail = p.MatchEmail && o.Verified
		return "", nil
	}
	return "Cette extension ne propose plus ce fournisseur.", nil
}
