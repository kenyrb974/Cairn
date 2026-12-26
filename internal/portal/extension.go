package portal

import (
	"context"
	"net/http"

	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Pages of extensions. The console had them drawn, one process for each
// customer, and saved them (tenant.Page): the portal only reads those of the
// customer of the current access, never runs an extension nor talks to one.

// extensionPages: only an owner sees them, and only while the customer can be
// read. A failure hides them, not the portal: the MongoDB account may date
// from before they existed.
func (s *Server) extensionPages(ctx context.Context, v *visit) []tenant.Page {
	if !v.access.Owner || v.view == nil {
		return nil
	}
	list, err := s.Store.PortalPages(ctx, v.access.Customer)
	if err != nil {
		s.Logf("portal: pages of extensions (are the rights of deploy/mongo-portal.js up to date?): %v", err)
	}
	return list
}

func (s *Server) extensionMenu(ctx context.Context, v *visit, lang string) []menuItem {
	var out []menuItem
	for _, p := range s.extensionPages(ctx, v) {
		out = append(out, menuItem{Key: "ext:" + p.Extension, URL: "/pages/" + p.Extension, Icon: "plug", Label: p.LabelIn(lang), Literal: true})
	}
	return out
}

type extensionData struct {
	tenant.Page
	View protocol.View
}

func (s *Server) extensionPage(w http.ResponseWriter, r *http.Request, v *visit) {
	for _, p := range s.extensionPages(r.Context(), v) {
		if view, ok := p.Views[s.langOf(r)]; ok && p.Extension == r.PathValue("extension") {
			title := view.Title
			if title == "" {
				title = p.LabelIn(s.langOf(r))
			}
			s.render(w, r, http.StatusOK, "extension", v, page{Title: title, Literal: true, Nav: "ext:" + p.Extension, Data: extensionData{p, view}})
			return
		}
	}
	s.render(w, r, http.StatusNotFound, "error", v, page{Title: "Page introuvable", Data: "Cette page n'existe pas, ou n'est plus proposée."})
}
