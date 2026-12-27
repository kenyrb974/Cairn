package web

import (
	"context"
	"errors"
	"slices"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// transfersTold is how many transfers, and requests, an extension may read.
const transfersTold = 200

// tellTransfers says to the extensions where the copies of servers stand.
// What may name a machine, another host or somebody of the team stays here:
// the notes and errors of the operations, and the names in the report.
func (s *Server) tellTransfers(ctx context.Context) (out protocol.Transfers, err error) {
	ts := s.transferStore()
	if ts == nil || s.Jobs == nil {
		return out, nil
	}
	list, err := ts.Transfers(ctx, transfersTold)
	if err != nil {
		return out, err
	}
	work := map[string]store.Job{} // the newest operation of each
	if len(list) > 0 {
		all, err := s.Jobs.Store.Jobs(ctx, 1000)
		if err != nil {
			return out, err
		}
		for _, j := range slices.Backward(all) {
			if j.Kind == jobCopy || j.Kind == jobReturn {
				work[j.Subject] = j
			}
		}
	}
	services := map[string]string{} // by server; "" when several share one
	inv, err := s.Store.LatestInventory(ctx)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return out, err
	}
	if inv != nil {
		for _, l := range inv.Links {
			if !l.Safe() {
				continue
			}
			server, service := l.Server.String(), l.Service.String()
			if had, ok := services[server]; ok && had != service {
				service = ""
			}
			services[server] = service
		}
	}
	for _, t := range list {
		j, ok := work[t.ID]
		x := s.tellTransfer(t, j, ok)
		x.Service = services[t.To]
		out.Transfers = append(out.Transfers, x)
	}
	if ps, ok := s.portalStore(); ok {
		asked, err := ps.ClientRequests(ctx, transfersTold)
		if err != nil {
			return out, err
		}
		for _, q := range asked {
			out.Requests = append(out.Requests, tellRequest(q, q.StateAt(s.Now())))
		}
	}
	return out, nil
}

func tellRequest(q tenant.Request, state string) protocol.TransferRequest {
	return protocol.TransferRequest{ID: q.ID, Customer: q.Customer, Service: q.Service, Backup: q.Backup != "", State: state, CreatedAt: q.CreatedAt}
}

func (s *Server) tellTransfer(t store.Transfer, j store.Job, known bool) protocol.Transfer {
	x := protocol.Transfer{ID: t.ID, Request: t.Request, Server: t.To, External: t.Outside, CreatedAt: t.CreatedAt, StartAt: t.StartAt}
	switch t.State {
	case store.TransferReady:
		x.State = protocol.TransferReady
	case store.TransferAccepted:
		x.State = protocol.TransferKept
	case store.TransferReturned:
		x.State = protocol.TransferReturned
	case store.TransferReturning:
		x.State = protocol.TransferReturning
	default:
		x.State = protocol.TransferCopying
	}
	if r := t.Report; r != nil {
		x.Report = &protocol.TransferReport{Checked: r.CheckedAt != nil, Files: r.Files, Bytes: r.Bytes, Skipped: r.Skipped, Databases: r.Databases, Copied: len(r.Copied)}
	}
	if x.State != protocol.TransferCopying && x.State != protocol.TransferReturning {
		return x
	}
	switch {
	case !known || !j.Open():
		x.State = protocol.TransferStopped
	case j.State == store.JobQueued && x.State == protocol.TransferCopying:
		x.State = protocol.TransferWaiting
	}
	for i, st := range j.Steps {
		if st.State == store.JobDone {
			continue
		}
		x.Step, x.StepAt, x.StepsOf, x.Done, x.Total = st.Key, i+1, len(j.Steps), st.Done, st.Total
		if left, ok := st.Remaining(s.Now()); ok {
			x.Remaining = int(left.Seconds())
		}
		break
	}
	return x
}
