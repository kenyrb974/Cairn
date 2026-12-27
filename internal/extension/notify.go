package extension

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// What an extension tells a customer. It never writes to anyone: the notice
// joins those of the portal, which sends it by the channels this customer
// chose, and only to who may open where it leads.

const (
	noticeRate   = 600.0 / 3600 // per second
	noticeBurst  = 100.0
	noticesDaily = 20 // for one customer, from one extension
	maxNoticeKey = 100
	noticeTitle  = 120 // characters
	noticeBody   = 500
)

// noticeTones, as the portal names them.
var noticeTones = map[string]string{"": "info", "info": "info", "ok": "ok", "warn": "warn", "error": "bad"}

// mayNotify reports whether what it told customers may still be shown.
func mayNotify(e store.Extension) bool {
	return e.Enabled && e.RevokedAt == nil && slices.Contains(e.Granted, PermNotify)
}

func (ses *session) notify(ctx context.Context, p protocol.CustomerNotice) (any, *protocol.Error) {
	s, id := ses.r.s, ses.r.ext.ID
	n := tenant.Notice{ID: tenant.NoticeID(id, p.Customer, p.Key), Extension: id, Customer: p.Customer, Service: p.Service, Link: p.Link}
	if bad := ses.checkNotice(p, &n); bad != nil {
		return nil, bad
	}
	if s.Portal == nil {
		return nil, fail(protocol.CodeUnavailable, "there is no customer portal")
	}
	set, err := s.Portal.PortalSettings(ctx)
	if err != nil {
		return nil, ses.unavailable(err)
	}
	if !set.Open {
		return nil, fail(protocol.CodeUnavailable, "the customer portal is closed")
	}
	owned, err := s.Portal.OwnedCustomers(ctx, s.Now())
	if err != nil {
		return nil, ses.unavailable(err)
	}
	if !slices.Contains(owned, p.Customer) {
		return nil, fail(protocol.CodeNotFound, "customer: nobody opens the portal for them")
	}
	if p.Service != "" {
		view, err := s.customerView(ctx, p.Customer)
		if err != nil {
			return nil, ses.unavailable(err)
		}
		if _, ok := view.Service(p.Service); !ok {
			return nil, fail(protocol.CodeNotFound, "service: not one of this customer")
		}
	}

	ses.r.asking.Lock() // counted one at a time
	defer ses.r.asking.Unlock()
	now := s.Now().UTC().Truncate(time.Millisecond)
	list, err := s.Portal.PortalNotices(ctx, p.Customer)
	if err != nil {
		return nil, ses.unavailable(err)
	}
	today := 0
	for _, old := range list {
		if old.ID == n.ID {
			return protocol.NotifyResult{}, nil
		}
		if old.Extension == id && now.Sub(old.At) < 24*time.Hour {
			today++
		}
	}
	if today >= noticesDaily || !ses.notices.take(now) {
		return nil, fail(protocol.CodeRateLimited, fmt.Sprintf("too many notices: %d a day for a customer, 600 an hour in all", noticesDaily))
	}
	n.At, n.ExpiresAt = now, now.Add(tenant.NoticeTTL)
	added, err := s.Portal.AddPortalNotice(ctx, n)
	if err != nil {
		return nil, ses.unavailable(err)
	}
	return protocol.NotifyResult{New: added}, nil
}

func (ses *session) checkNotice(p protocol.CustomerNotice, n *tenant.Notice) *protocol.Error {
	if p.Key == "" || len(p.Key) > maxNoticeKey || !utf8.ValidString(p.Key) {
		return fail(protocol.CodeInvalidParams, "key: 1 to 100 bytes")
	}
	tone, ok := noticeTones[p.Tone]
	if !ok {
		return fail(protocol.CodeInvalidParams, "tone: ok, warn, error or info")
	}
	n.Tone = tone
	for _, x := range []struct {
		name string
		in   map[string]string
		out  *map[string]string
		max  int
		must bool
	}{{"title", p.Title, &n.Title, noticeTitle, true}, {"body", p.Body, &n.Body, noticeBody, false}} {
		texts := map[string]string{}
		for lang, text := range x.in {
			text = strings.TrimSpace(text)
			if !slices.Contains(portalLangs, lang) || !utf8.ValidString(text) || utf8.RuneCountInString(text) > x.max || strings.ContainsRune(text, 0) {
				return fail(protocol.CodeInvalidParams, fmt.Sprintf(`%s: "fr" and "en", %d characters at most`, x.name, x.max))
			}
			if text != "" {
				texts[lang] = text
			}
		}
		// One language stands for the other.
		one := cmp.Or(texts["fr"], texts["en"])
		if one == "" {
			if x.must {
				return fail(protocol.CodeInvalidParams, x.name+": missing")
			}
			continue
		}
		for _, lang := range portalLangs {
			texts[lang] = cmp.Or(texts[lang], one)
		}
		*x.out = texts
	}
	if l := p.Link; l != nil {
		if l.Portal != "" || l.Service != "" {
			if err := checkPlace(*l); err != nil {
				return fail(protocol.CodeInvalidParams, "link: unknown page of the portal, or a path or a service too many")
			}
		} else if !slices.Contains(portalPaths(ses.m), l.Path) {
			return fail(protocol.CodeInvalidParams, `link: "" or a page of ui.portal_pages`)
		}
		n.Link = &protocol.Link{Path: l.Path, Portal: l.Portal, Service: l.Service}
	}
	return nil
}

// portalPaths are the pages of an extension for customers, "" being the main
// one.
func portalPaths(m *Manifest) []string {
	if m.UI == nil || m.UI.Portal == "" {
		return nil
	}
	out := []string{""}
	for _, p := range m.UI.PortalPages {
		out = append(out, p.Path)
	}
	return out
}
