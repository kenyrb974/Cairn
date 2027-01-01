package extension

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// PanelGrant is asserted by an authenticated panel backend, never a browser.
type PanelGrant struct {
	UUID            string `json:"uuid"`
	Write           bool   `json:"write"`
	OwnerExternalID string `json:"owner_external_id"`
}

type PanelRequest struct {
	Actor    string            `json:"actor"`
	Servers  []PanelGrant      `json:"servers"`
	Customer string            `json:"customer,omitempty"`
	Path     string            `json:"path,omitempty"`
	Lang     string            `json:"lang,omitempty"`
	Form     string            `json:"form,omitempty"`
	Values   map[string]string `json:"values,omitempty"`
	Version  string            `json:"version,omitempty"`
	Confirm  bool              `json:"confirm,omitempty"`
}

type PanelPage struct {
	Customer string            `json:"customer"`
	Name     string            `json:"name"`
	Writable bool              `json:"writable"`
	Services map[string]string `json:"services"` // public service ID -> panel UUID
	View     protocol.View     `json:"view"`
	Version  string            `json:"version"`
}

var ErrPanelDenied = errors.New("panel access denied")
var ErrPanelChanged = errors.New("panel page changed")

// panelCustomers deliberately requires access to every server of the customer:
// existing extension pages can contain all their services, including secrets in
// future versions. Partial delegates must never receive a partially redacted page.
func panelCustomers(inv *core.Inventory, source, customerSource string, grants []PanelGrant, now time.Time) map[string]PanelPage {
	allowed := map[string]PanelGrant{}
	for _, g := range grants {
		allowed[g.UUID] = g
	}
	ix := tenant.NewIndex(inv, nil, nil)
	out := map[string]PanelPage{}
	for _, c := range inv.Customers {
		if c.Ref.System+":"+c.Ref.Instance != customerSource {
			continue
		}
		ref := c.Ref.String()
		v, err := ix.View(tenant.Access{Customer: ref, Rights: tenant.OwnerRights()}, now)
		if err != nil {
			continue
		}
		p := PanelPage{Customer: tenant.Hash("panel|" + ref)[:16], Name: v.Name, Writable: true, Services: map[string]string{}}
		complete := true
		for _, svc := range v.Services {
			if svc.Server == nil {
				complete = false
				break
			}
			srv, ok := serverIn(inv, v.ServerOf(inv, svc.ID))
			grant, granted := allowed[srv.UUID]
			if !ok || srv.Ref.Instance != source || srv.Ref.System != "pterodactyl" || !granted || srv.UUID == "" || grant.OwnerExternalID == "" || grant.OwnerExternalID != c.Ref.ID {
				complete = false
				break
			}
			p.Services[svc.ID] = srv.UUID
			p.Writable = p.Writable && grant.Write
		}
		if complete && len(p.Services) > 0 {
			out[ref] = p
		}
	}
	return out
}

func panelVersion(v protocol.View) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Panel uses the same isolated customer process, storage keys, forms and lock
// as the portal. It does not create a portal account or require a public portal.
func (s *Supervisor) Panel(ctx context.Context, id, source, customerSource string, in PanelRequest) ([]PanelPage, error) {
	if s.Portal == nil || in.Actor == "" || len(in.Actor) > 100 || len(in.Servers) > 500 || len(in.Values) > 30 {
		return nil, ErrPanelDenied
	}
	if in.Lang != "en" {
		in.Lang = "fr"
	}
	ext, err := s.Store.ExtensionByID(ctx, id)
	if err != nil {
		return nil, ErrNotRunning
	}
	ses := s.session(id)
	if ses == nil || ses.r.key != runKey(ext) || portalLabel(ext, "") == "" {
		return nil, ErrNotRunning
	}
	if !slices.Contains(portalPaths(ses.m), in.Path) {
		return nil, ErrPanelDenied
	}
	inv, err := s.inventory(ctx)
	if err != nil || inv == nil || len(inv.Errors) > 0 || s.Now().Sub(inv.CollectedAt) > 30*time.Minute {
		return nil, ErrPanelDenied
	}
	groups := panelCustomers(inv, source, customerSource, in.Servers, s.Now())
	out := []PanelPage{}
	for ref, p := range groups {
		if in.Customer != "" && in.Customer != p.Customer {
			continue
		}
		if in.Form != "" && (in.Customer == "" || !p.Writable || !ses.can(PermEntries)) {
			return nil, ErrPanelDenied
		}
		release, err := s.reserve(ctx, id, ref)
		if err != nil {
			return nil, err
		}
		err = func() error {
			defer release()
			view, err := s.customerView(ctx, ref)
			if err != nil {
				return err
			}
			about, err := s.customerOf(ctx, ext, view, ref)
			if err != nil {
				return err
			}
			return s.forCustomer(ctx, ses.r, ext, ref, s.Timing.Call*3, func(c context.Context, one *session) error {
				one.view.Store(view)
				draw := func() error {
					p.View = protocol.View{}
					if err := one.conn.call(c, protocol.MethodPortal, protocol.PortalParams{Path: in.Path, Lang: in.Lang, Customer: about}, &p.View); err != nil {
						return err
					}
					return checkPortalView(&p.View, ses.can(PermEntries), ses.can(PermRequests), portalPaths(ses.m))
				}
				if err := draw(); err != nil {
					return err
				}
				if in.Form != "" {
					if in.Version != panelVersion(p.View) {
						return ErrPanelChanged
					}
					f := FormOf(&p.View, in.Form)
					if f == nil || f.Confirm != "" && !in.Confirm {
						return ErrPanelDenied
					}
					values, problems := ReadForm(f, func(name string) string { return in.Values[name] })
					if len(problems) > 0 {
						return ErrPanelDenied
					}
					for key := range in.Values {
						if _, ok := values[key]; !ok {
							return ErrPanelDenied
						}
					}
					one.sender = tenant.OwnerRights()
					one.acting.Store(true)
					var result protocol.FormResult
					err := one.conn.call(c, protocol.MethodPortalForm, protocol.PortalFormParams{Path: in.Path, Lang: in.Lang, Customer: about, Form: in.Form, Values: values}, &result)
					one.acting.Store(false)
					if err != nil {
						return err
					}
					if err := checkResult(f, &result); err != nil {
						return err
					}
					if len(result.Errors) > 0 {
						return ErrPanelDenied
					}
					s.stale.Store([2]string{id, ref}, true)
					if err := draw(); err != nil {
						return err
					}
				}
				p.Version = panelVersion(p.View)
				if !p.Writable {
					for i := range p.View.Blocks {
						if p.View.Blocks[i].Type == "form" {
							p.View.Blocks[i] = protocol.Block{Type: "text"}
						}
					}
				}
				return nil
			})
		}()
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if in.Customer != "" && len(out) == 0 {
		return nil, ErrPanelDenied
	}
	slices.SortFunc(out, func(a, b PanelPage) int {
		if a.Customer < b.Customer {
			return -1
		}
		if a.Customer > b.Customer {
			return 1
		}
		return 0
	})
	return out, nil
}
