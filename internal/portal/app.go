package portal

import (
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	branding "github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/webpush"
)

// The portal as an application: phones install it from the site, without a
// store, and it receives notifications. Off until the hoster turns it on.

//go:embed app
var appFiles embed.FS

const (
	appKey       = "app"
	appPath      = "/application"
	manifestPath = "/app.webmanifest"
	workerPath   = "/service-worker.js" // at the root: it must cover every page
	scriptPath   = "/app/app.js"
	iconPath     = "/app/icone/"
	badgeIcon    = "contour"
	deviceCookie = "cairn_appareil" // PushDevice.ID of this browser
	deviceTTL    = 400 * 24 * time.Hour

	pushTTL    = 24 * time.Hour
	maxPushed  = 300 // as maxMailed
	maxAtOnce  = 3   // beyond, a single notification sums up
	maxPushRun = 300 // characters of a text
)

func appFile(name string) []byte {
	b, err := appFiles.ReadFile("app/" + name)
	if err != nil {
		panic(err) // embedded
	}
	return b
}

func scriptURL() string { return scriptPath + "?v=" + tenant.Hash(string(appFile("app.js")))[:12] }

// appHead is what the pages say to phones.
type appHead struct {
	Icon, Script string
	Colors       []appColor
}

type appColor struct{ Media, Color string }

func (s *Server) appHead(set tenant.Settings, theme branding.Theme, mode string) *appHead {
	if !set.App {
		return nil
	}
	color := s.Brand.Current().Color
	day, night := theme.Swatches(color)
	h := &appHead{Icon: s.iconURL(set, "180"), Script: scriptURL()}
	switch mode {
	case branding.ModeLight:
		h.Colors = []appColor{{"", day.Rail}}
	case branding.ModeDark:
		h.Colors = []appColor{{"", night.Rail}}
	default:
		h.Colors = []appColor{{"(prefers-color-scheme: light)", day.Rail}, {"(prefers-color-scheme: dark)", night.Rail}}
	}
	return h
}

func (s *Server) appColors(set tenant.Settings) (background, accent string) {
	return branding.ThemeOf(set.Theme, set.Themes...).AppColors(set.Mode, s.Brand.Current().Color)
}

func (s *Server) iconURL(set tenant.Settings, name string) string {
	return iconPath + name + "?v=" + s.Brand.AppIconMark(s.appColors(set))
}

// app serves a file of the application, while there is one.
func (s *Server) app(h openHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		set, err := s.Store.PortalSettings(r.Context())
		if err != nil {
			s.Logf("portal: application: %v", err)
			http.Error(w, "store unavailable", http.StatusServiceUnavailable)
			return
		}
		if !set.App {
			http.NotFound(w, r)
			return
		}
		h(w, r, set.With(s.Defaults))
	}
}

func (s *Server) manifest(w http.ResponseWriter, r *http.Request, set tenant.Settings) {
	background, _ := s.appColors(set)
	type icon struct {
		Src     string `json:"src"`
		Sizes   string `json:"sizes"`
		Type    string `json:"type"`
		Purpose string `json:"purpose"`
	}
	var icons []icon
	for _, n := range branding.AppIconSizes {
		if n >= 192 { // drawn to be cut by the phone, and whole when it is not
			size := strconv.Itoa(n)
			for _, purpose := range []string{"any", "maskable"} {
				icons = append(icons, icon{s.iconURL(set, size), size + "x" + size, branding.PNG, purpose})
			}
		}
	}
	name := s.brand(set)
	w.Header().Set("Content-Type", "application/manifest+json")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Add("Vary", "Accept-Language, Cookie")
	json.NewEncoder(w).Encode(map[string]any{"id": "/", "name": name, "short_name": name, "lang": s.langOf(r), "start_url": "/", "scope": "/",
		"display": "standalone", "background_color": background, "theme_color": background, "icons": icons})
}

func (s *Server) appIcon(w http.ResponseWriter, r *http.Request, set tenant.Settings) {
	var data []byte
	var err error
	name := r.PathValue("name")
	size, _ := strconv.Atoi(name)
	switch {
	case name == badgeIcon:
		data, err = s.Brand.AppBadge()
	case slices.Contains(branding.AppIconSizes, size):
		background, accent := s.appColors(set)
		data, err = s.Brand.AppIcon(size, background, accent)
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.Logf("portal: icon: %v", err)
		http.Error(w, "icon unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", branding.PNG)
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Write(data)
}

func (s *Server) script(name, cache string) openHandler {
	data := appFile(name)
	return func(w http.ResponseWriter, r *http.Request, _ tenant.Settings) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", cache)
		w.Write(data)
	}
}

// --- the page -------------------------------------------------------------------

type appData struct {
	Key     string // "" when notifications cannot be sent
	Here    string // id of this device, "" when it receives nothing
	Devices []deviceRow
	Kinds   []mailRow
	Lock    lockData
}

type deviceRow struct {
	tenant.PushDevice
	Here, Silent bool // Silent: its owner must turn it on again
}

// receives reports whether a device may be written to now.
func receives(set tenant.Settings, acc tenant.Account, d tenant.PushDevice) bool {
	return set.PushKey != nil && d.Key == set.PushKey.Public && d.Trusted(set, acc)
}

func deviceOf(r *http.Request) string {
	c, err := r.Cookie(deviceCookie)
	if err != nil {
		return ""
	}
	return c.Value
}

func (s *Server) pushKey(set tenant.Settings) (*webpush.Key, error) {
	if !set.App || set.PushKey == nil {
		return nil, errors.New("notifications are off")
	}
	return set.PushKey.Open(s.Box)
}

func (s *Server) appPage(w http.ResponseWriter, r *http.Request, v *visit) {
	if !v.set.App {
		s.after(w, r, v, "", msg{}, store.ErrNotFound)
		return
	}
	d := appData{Lock: s.lockData(r, v)}
	if _, err := s.pushKey(v.set); err != nil {
		s.Logf("portal: notifications: %v", err)
	} else {
		d.Key = v.set.PushKey.Public
	}
	here := deviceOf(r)
	for _, x := range slices.Backward(v.acc.Devices) {
		row := deviceRow{x, x.ID == here, !receives(v.set, v.acc, x)}
		if row.Here && !row.Silent {
			d.Here = x.ID
		}
		d.Devices = append(d.Devices, row)
	}
	for _, k := range tenant.PushKinds {
		if s.offers(r.Context(), v, k) {
			d.Kinds = append(d.Kinds, mailRow{k, cmp.Or(mailLabels[k], "Réponse à un de mes tickets"), !slices.Contains(v.acc.PushOff, k)})
		}
	}
	s.render(w, r, http.StatusOK, "app", v, page{Title: "Application mobile", Desc: "Cet espace sur votre téléphone, avec des notifications.", Nav: appKey, Data: d})
}

// deviceAdd keeps the subscription the browser has just made.
func (s *Server) deviceAdd(w http.ResponseWriter, r *http.Request, v *visit) {
	if !v.set.App {
		s.after(w, r, v, "", msg{}, store.ErrNotFound)
		return
	}
	refuse := func(text string) { s.redirect(w, r, v, appPath, &flash{Tone: "bad", Text: m(text)}) }
	if _, err := s.pushKey(v.set); err != nil {
		s.Logf("portal: notifications: %v", err)
		refuse("Les notifications ne sont pas disponibles pour le moment.")
		return
	}
	now := s.Now().UTC().Truncate(time.Millisecond)
	d := tenant.PushDevice{ID: tenant.NewID(), Key: v.set.PushKey.Public, Name: cmp.Or(tenant.Device(r.UserAgent()), "?"), Lang: s.langOf(r),
		Stamp: v.acc.Stamp(), Provider: v.sess.provider, Since: now, Proven: now,
		Subscription: webpush.Subscription{Endpoint: r.PostFormValue("endpoint"), P256dh: r.PostFormValue("p256dh"), Auth: r.PostFormValue("auth")}}
	if err := s.Push.Check(d.Subscription); err != nil {
		refuse("Ce navigateur utilise un service de notification que nous ne connaissons pas. Essayez avec Chrome, Edge, Firefox ou Safari.")
		return
	}
	if old, ok := v.acc.Device(deviceOf(r)); ok {
		d.ID, d.Since = old.ID, old.Since
	}
	// What they can read here already is not news.
	list, _, err := s.everything(r.Context(), v.set, v.acc)
	if err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	pushed := remembered(v.acc.PushedKeys, list)
	err = s.audited(r, v.acc.ID, "client.device", "client:"+v.acc.ID, "notifications sur "+d.Name, func(ctx context.Context) error {
		return errors.Join(s.Store.SetClientPushed(ctx, v.acc.ID, pushed), s.Store.SaveClientDevice(ctx, v.acc.ID, d))
	})
	if err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	http.SetCookie(w, s.cookie(r, deviceCookie, d.ID, deviceTTL))
	s.greet(v.set, v.acc, d)
	s.after(w, r, v, appPath, m("Notifications activées sur cet appareil. Une première arrive dans quelques secondes."), nil)
}

func remembered(old []string, list []notice) []string {
	var keys []string
	for _, n := range list {
		keys = append(keys, n.Key)
	}
	return mailed(old, keys)
}

// greet shows that it works.
func (s *Server) greet(set tenant.Settings, acc tenant.Account, d tenant.PushDevice) {
	s.post("first notification", func(ctx context.Context) error {
		_, err := s.push(ctx, set, acc, []tenant.PushDevice{d}, bulletin{Text: func(lang string) string {
			return s.say(lang, m("Les notifications fonctionnent sur cet appareil."))
		}, URL: appPath, Urgent: true})
		return err
	})
}

func (s *Server) deviceTry(w http.ResponseWriter, r *http.Request, v *visit) {
	d, ok := v.acc.Device(deviceOf(r))
	if !v.set.App || !ok || !receives(v.set, v.acc, d) {
		s.after(w, r, v, "", msg{}, store.ErrNotFound)
		return
	}
	if !s.tries.Allow(v.acc.ID, s.Now()) {
		s.redirect(w, r, v, appPath, &flash{Tone: "bad", Text: m("Trop d'essais. Réessayez dans une minute.")})
		return
	}
	s.greet(v.set, v.acc, d)
	s.after(w, r, v, appPath, m("Essai envoyé. S'il n'arrive pas, regardez les réglages de notification de votre téléphone."), nil)
}

func (s *Server) deviceRemove(w http.ResponseWriter, r *http.Request, v *visit) {
	d, ok := v.acc.Device(r.PostFormValue("device"))
	if !ok {
		s.after(w, r, v, "", msg{}, store.ErrNotFound)
		return
	}
	err := s.audited(r, v.acc.ID, "client.device", "client:"+v.acc.ID, "plus de notifications sur "+d.Name, func(ctx context.Context) error {
		return s.Store.RemoveClientDevice(ctx, v.acc.ID, d.ID)
	})
	s.after(w, r, v, appPath, m("Cet appareil ne recevra plus de notifications."), err)
}

func (s *Server) pushChoice(w http.ResponseWriter, r *http.Request, v *visit) {
	if !v.set.App {
		s.after(w, r, v, "", msg{}, store.ErrNotFound)
		return
	}
	var off []string
	for _, k := range tenant.PushKinds {
		offered := s.offers(r.Context(), v, k)
		if offered && !slices.Contains(r.PostForm["kind"], k) || !offered && slices.Contains(v.acc.PushOff, k) {
			off = append(off, k)
		}
	}
	list, _, err := s.everything(r.Context(), v.set, v.acc)
	if err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	pushed := remembered(v.acc.PushedKeys, list) // what was off until now is not news either
	err = s.audited(r, v.acc.ID, "client.device", "client:"+v.acc.ID, "sans : "+strings.Join(off, ","), func(ctx context.Context) error {
		return errors.Join(s.Store.SetClientPushed(ctx, v.acc.ID, pushed), s.Store.SetClientPushOff(ctx, v.acc.ID, off))
	})
	s.after(w, r, v, appPath, m("Choix enregistré."), err)
}

// proveDevice lets the device of a visitor speak again after a change of
// password: they have just signed in there.
func (s *Server) proveDevice(r *http.Request, v *visit) {
	d, ok := v.acc.Device(deviceOf(r))
	if !ok || !v.set.App || d.Trusted(v.set, v.acc) {
		return
	}
	d.Stamp, d.Provider, d.Proven = v.acc.Stamp(), v.sess.provider, s.Now().UTC().Truncate(time.Millisecond)
	ctx, cancel := detached(r)
	defer cancel()
	if err := s.Store.SaveClientDevice(ctx, v.acc.ID, d); err != nil {
		s.Logf("portal: device: %v", err)
		return
	}
	v.acc.Devices = tenant.AddDevice(v.acc.Devices, d)
}

// dropOtherDevices goes with the end of the other sessions. Silence would not
// do: Stamp comes back to what it was once the second factor is off again.
func (s *Server) dropOtherDevices(r *http.Request, v *visit) {
	ctx, cancel := detached(r)
	defer cancel()
	for _, d := range v.acc.Devices {
		if d.ID == deviceOf(r) {
			continue
		}
		if err := s.Store.RemoveClientDevice(ctx, v.acc.ID, d.ID); err != nil {
			s.Logf("portal: device: %v", err)
		}
	}
}

// leaveDevice stops the notifications where someone signs out: the phone may
// change hands.
func (s *Server) leaveDevice(r *http.Request, account string) error {
	id := deviceOf(r)
	if id == "" {
		return nil
	}
	ctx, cancel := detached(r)
	defer cancel()
	if err := s.Store.RemoveClientDevice(ctx, account, id); !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return nil
}

// --- sending --------------------------------------------------------------------

// bulletin is one notification, for every device.
type bulletin struct {
	Text   func(lang string) string
	URL    string
	Tag    string // a later one with the same tag takes its place; may be empty
	Unread int
	Urgent bool
}

// push writes to the devices, and forgets those that left. sent is false when
// none was reached.
func (s *Server) push(ctx context.Context, set tenant.Settings, acc tenant.Account, devices []tenant.PushDevice, p bulletin) (sent bool, err error) {
	key, err := s.pushKey(set)
	if err != nil {
		return false, err
	}
	var failed error
	for _, d := range devices {
		body := []rune(p.Text(d.Lang))
		if len(body) > maxPushRun {
			body = append(body[:maxPushRun-1], '…')
		}
		payload, err := json.Marshal(map[string]any{"title": s.brand(set), "body": string(body), "url": p.URL, "tag": p.Tag, "lang": d.Lang, "unread": p.Unread,
			"icon": s.iconURL(set, "192"), "badge": s.iconURL(set, badgeIcon)})
		if err != nil {
			return sent, err
		}
		err = s.Push.Send(ctx, key, set.PublicURL, d.Subscription, webpush.Message{Payload: payload, TTL: pushTTL, Urgent: p.Urgent})
		switch {
		case errors.Is(err, webpush.ErrGone):
			err = s.Store.RemoveClientDevice(ctx, acc.ID, d.ID)
		case err == nil:
			sent = true
		}
		failed = errors.Join(failed, err)
	}
	return sent, failed
}

func pushKind(n notice) string {
	if strings.HasPrefix(n.Kind, "ticket.") {
		return tenant.PushTickets
	}
	return mailKind(n)
}

// PushNews sends to the devices what is new since the last time.
func (s *Server) PushNews(ctx context.Context) error {
	set, err := s.Store.PortalSettings(ctx)
	if err != nil || !set.Open || !set.App {
		return err
	}
	set = set.With(s.Defaults)
	if _, err := s.pushKey(set); err != nil {
		return err
	}
	list, err := s.Store.ClientsToPush(ctx)
	if err != nil {
		return err
	}
	var failed error
	for _, acc := range list {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.pushNewsTo(ctx, set, acc); err != nil {
			failed = err // the others still get theirs
		}
	}
	return failed
}

func (s *Server) pushNewsTo(ctx context.Context, set tenant.Settings, acc tenant.Account) error {
	devices := slices.DeleteFunc(slices.Clone(acc.Devices), func(d tenant.PushDevice) bool { return !receives(set, acc, d) })
	if len(devices) == 0 {
		return nil
	}
	all, ok, err := s.everything(ctx, set, acc)
	if err != nil || !ok {
		return err
	}
	var news []notice
	unread := 0
	for _, n := range all {
		if !n.Read {
			unread++
		}
		on := func(kind string) bool { return set.Offered(kind) && !slices.Contains(acc.PushOff, kind) }
		if !n.Read && !slices.Contains(acc.PushedKeys, n.Key) && (on(pushKind(n)) || len(n.Services) > 0 && on(tenant.MailIncidents)) {
			news = append(news, n)
		}
	}
	if len(news) == 0 {
		return nil
	}
	// Written down first, as for e-mails.
	if err := s.Store.SetClientPushed(ctx, acc.ID, remembered(acc.PushedKeys, news)); err != nil {
		return err
	}
	var out []bulletin
	if len(news) > maxAtOnce {
		out = append(out, bulletin{Text: func(lang string) string {
			return s.say(lang, m("%s nouvelles notifications.", strconv.Itoa(len(news))))
		}, URL: "/notifications", Tag: "resume", Urgent: true})
	} else {
		for _, n := range slices.Backward(news) { // the newest one last, on top
			out = append(out, bulletin{Text: func(lang string) string { return s.pushText(lang, n) }, URL: cmp.Or(n.URL, "/notifications"),
				Tag: tenant.Hash(n.Key)[:16], Urgent: pushKind(n) != tenant.MailNews || len(n.Services) > 0})
		}
	}
	reached, failed := false, error(nil)
	for _, p := range out {
		p.Unread = unread
		sent, err := s.push(ctx, set, acc, devices, p)
		reached, failed = reached || sent, errors.Join(failed, err)
	}
	if failed != nil && !reached { // nobody got anything: next time
		back, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		failed = errors.Join(failed, s.Store.SetClientPushed(back, acc.ID, acc.PushedKeys))
	}
	return failed
}

// pushSignIn tells the devices of an account that another one came in.
func (s *Server) pushSignIn(set tenant.Settings, a tenant.Account, l tenant.Login) {
	devices := slices.DeleteFunc(slices.Clone(a.Devices), func(d tenant.PushDevice) bool { return !receives(set, a, d) })
	if !set.App || len(devices) == 0 || slices.Contains(a.PushOff, tenant.MailSecurity) {
		return
	}
	s.post("new device", func(ctx context.Context) error {
		_, err := s.push(ctx, set, a, devices, bulletin{Text: func(lang string) string {
			return s.say(lang, m("Connexion à votre compte depuis un nouvel appareil : %s.", cmp.Or(l.Device, s.say(lang, m("Appareil inconnu")))))
		}, URL: "/securite", Urgent: true})
		return err
	})
}

func (s *Server) pushText(lang string, n notice) string {
	line := s.say(lang, n.Text)
	if len(n.Services) > 0 {
		line = s.say(lang, m("%s (vos services concernés : %s)", line, serviceNames(n.Services)))
	}
	if body := s.say(lang, n.Body); body != "" && utf8.RuneCountInString(line) < maxPushRun {
		line += "\n" + body
	}
	return line
}
