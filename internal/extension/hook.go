package extension

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Messages an extension receives from outside: from another program, at an
// address an administrator made for it, and from another extension.

const (
	// MaxHookBody leaves room, once written as JSON, in one message.
	MaxHookBody    = 128 << 10
	maxHookHeaders = 40
	hookRate       = 5.0 // per second, for one extension
	hookBurst      = 50.0

	maxPublished = 64 << 10
	maxEventID   = 100
	publishRate  = 5.0
	publishBurst = 100.0
)

var (
	// ErrNoHook: wrong address. It never tells which part is wrong.
	ErrNoHook = errors.New("adresse inconnue")
	ErrBusy   = errors.New("trop de messages")
)

// --- addresses ---------------------------------------------------------------------

// NewHook makes the secret part of the address of a webhook. The one before
// stops working. Only its hash is kept.
func (a *Admin) NewHook(ctx context.Context, actor, id, name string) (token string, err error) {
	err = a.audited(ctx, actor, "webhook", id, name, func() error {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return err
		}
		token = base64.RawURLEncoding.EncodeToString(raw)
		_, err := change(ctx, a.Store, id, func(e *store.Extension) error {
			m, err := ManifestOf(*e, e.Version)
			if err != nil {
				return err
			}
			if !m.hasHook(name) {
				return errors.New("cette extension n'a pas cette adresse")
			}
			if e.Hooks == nil {
				e.Hooks = map[string]string{}
			}
			e.Hooks[name] = hookHash(token)
			return nil
		})
		return err
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// RemoveHook closes an address.
func (a *Admin) RemoveHook(ctx context.Context, actor, id, name string) error {
	return a.audited(ctx, actor, "webhook.remove", id, cut(name, 60), func() error {
		_, err := change(ctx, a.Store, id, func(e *store.Extension) error {
			if e.Hooks[name] == "" {
				return errors.New("cette adresse n'existe pas")
			}
			delete(e.Hooks, name)
			return nil
		})
		return err
	})
}

func hookHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (m *Manifest) hasHook(name string) bool {
	return slices.ContainsFunc(m.Webhooks, func(h HookDecl) bool { return h.Name == name })
}

// Hook hands a message to the extension and waits for its answer: the sender
// is told it arrived only when it did, and sends it again otherwise.
func (s *Supervisor) Hook(ctx context.Context, id, token string, p protocol.WebhookParams) error {
	if CheckID(id) != nil || !keyRE.MatchString(p.Name) || len(token) > 100 {
		return ErrNoHook
	}
	e, err := s.Store.ExtensionByID(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return ErrNoHook
	}
	if err != nil {
		return err
	}
	if want := e.Hooks[p.Name]; want == "" || subtle.ConstantTimeCompare([]byte(want), []byte(hookHash(token))) != 1 {
		return ErrNoHook
	}
	ses := s.session(id)
	if ses == nil {
		return ErrNotRunning
	}
	if !ses.can(PermWebhook) || !ses.m.hasHook(p.Name) {
		return ErrNoHook
	}
	if !ses.hooks.take(s.Now()) {
		return ErrBusy
	}
	c, cancel := context.WithTimeout(ctx, s.Timing.Call)
	defer cancel()
	if err := ses.conn.call(c, protocol.MethodWebhook, p, nil); err != nil {
		ses.r.log.add(s.Now(), "cairn", "message reçu à l'adresse "+p.Name+", non traité : "+err.Error())
		return err
	}
	return nil
}

// HookHeaders keeps what tells about the message: its kind, and what proves
// who sent it. Never what the proxies add, nor a credential meant for Cairn.
func HookHeaders(h map[string][]string) map[string]string {
	out := map[string]string{}
	for name, v := range h {
		n := strings.ToLower(name)
		known := n == "content-type" || n == "user-agent" || strings.HasPrefix(n, "x-") || strings.HasPrefix(n, "webhook-") || strings.HasSuffix(n, "-signature")
		if !known || strings.HasPrefix(n, "x-forwarded") || strings.HasPrefix(n, "x-real-") || strings.HasPrefix(n, "x-original-") ||
			len(v) == 0 || len(v[0]) > 1024 || !utf8.ValidString(v[0]) || len(out) >= maxHookHeaders {
			continue
		}
		out[n] = v[0]
	}
	return out
}

// --- between extensions ----------------------------------------------------------------

var topicRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}(\.[a-z][a-z0-9_]{0,40}){0,3}$`)

// checkForeign reads "org.example.shop:order.paid", an event of another extension.
func checkForeign(typ, self string) error {
	id, topic, _ := strings.Cut(typ, ":")
	if err := CheckID(id); err != nil {
		return err
	}
	if id == self {
		return fmt.Errorf("événement %q : c'est le sien", typ)
	}
	if !topicRE.MatchString(topic) {
		return fmt.Errorf("événement %q : nom invalide", typ)
	}
	return nil
}

// publishEvent sends an event of this extension to those that asked for it.
// One that may read less than the sender receives nothing: a message must not
// carry what was refused to it.
func (ses *session) publishEvent(ctx context.Context, p protocol.PublishParams) *protocol.Error {
	if !slices.Contains(ses.m.Publishes, p.Event) {
		return fail(protocol.CodeInvalidParams, "event not declared in publishes: "+cut(p.Event, 60))
	}
	if len(p.ID) > maxEventID || !utf8.ValidString(p.ID) {
		return fail(protocol.CodeInvalidParams, "id: 100 bytes at most")
	}
	if len(p.Data) > maxPublished {
		return fail(protocol.CodeQuota, "data larger than 64 KiB")
	}
	s := ses.r.s
	now := s.Now()
	if !ses.events.take(now) {
		return fail(protocol.CodeRateLimited, "too many events")
	}
	if len(p.Data) == 0 {
		p.Data = json.RawMessage("null")
	}
	from := ses.r.ext.ID
	e := newEvent(from+":"+p.Event, rand.Text(), from, now, p.Data)
	if p.ID != "" { // its own id: published twice, received once
		sum := sha256.Sum256([]byte(e.Type + "\x00" + p.ID))
		e.ID = hex.EncodeToString(sum[:16])
	}

	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	list, err := s.Store.Extensions(c)
	if err != nil {
		return ses.unavailable(err)
	}
	needs := ConsolePerms(ses.granted)
	var out []store.ExtensionEvent
	for _, x := range list {
		m := receives(x)
		if m == nil || !wantsEvent(m, x.Granted, e.Type) {
			continue
		}
		if len(Missing(needs, ConsolePerms(x.Granted))) > 0 {
			s.note(x.ID, "événement "+e.Type+" non reçu : "+from+" peut lire plus de choses qu'elle")
			continue
		}
		out = append(out, s.envelope(x.ID, e, needs))
	}
	if err := s.queue(c, out); err != nil {
		return ses.unavailable(err)
	}
	return nil
}
