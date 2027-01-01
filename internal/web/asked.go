package web

import (
	"context"
	"runtime/debug"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

const askedEvery = time.Minute

// WatchRequests tells the team's channels about what customers wait for,
// until ctx is done.
func (s *Server) WatchRequests(ctx context.Context) {
	t := time.NewTicker(askedEvery)
	defer t.Stop()
	for {
		s.alertRequests(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) alertRequests(ctx context.Context) {
	defer func() {
		if v := recover(); v != nil {
			s.Logf("demandes des clients : erreur interne : %v\n%s", v, debug.Stack())
		}
	}()
	if !s.Alerts.Listening(alert.KindRequest) {
		return
	}
	c, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	list, err := s.askedByClients(c)
	if err != nil { // not knowing, say nothing: the next minute will
		if ctx.Err() == nil {
			s.Logf("demandes des clients : %v", err)
		}
		return
	}
	s.Alerts.Requests(ctx, list)
}

// askedByClients lists what waits for a person, without the name of the
// customer: the channels may be outside.
func (s *Server) askedByClients(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	requests, err := s.waitingRequests(ctx, nil)
	if err != nil {
		return nil, err
	}
	for _, q := range requests {
		what := "copier un serveur venu d'ailleurs"
		if q.Backup != "" {
			what = "remettre une sauvegarde"
		}
		out["transfer:"+q.ID] = q.Name + " : " + what + " (page « Transferts »)"
	}
	if ts, ok := s.portalStore(); ok {
		handovers, err := ts.Handovers(ctx, 500)
		if err != nil {
			return nil, err
		}
		for _, h := range handovers {
			if h.State == tenant.HandoverConfirmed {
				out["handover:"+h.ID] = h.Name + " : changer de titulaire, les deux clients sont d'accord (page « Cessions »)"
			}
		}
	}
	if st, ok := s.proposalStore(); ok {
		proposals, err := st.Proposals(ctx, "", proposalsShown)
		if err != nil {
			return nil, err
		}
		exts, err := st.Extensions(ctx)
		if err != nil {
			return nil, err
		}
		from := map[string]store.Extension{}
		for _, e := range exts {
			from[e.ID] = e
		}
		for _, p := range proposals {
			if p.Customer != "" && p.Now(s.Now()) == store.ProposalOpen && stillAsked(p, from[p.Extension]) {
				out["proposal:"+p.ID] = firstNonEmpty(p.Title, p.Service, p.Target) + " : " + proposalActions[p.Action].label + " (page « Demandes à approuver »)"
			}
		}
	}
	return out, nil
}
