package portal

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/webpush"
)

// pushService stands for that of Apple or Google, and for the phones.
type pushService struct {
	*httptest.Server
	code   atomic.Int32
	got    chan pushedTo
	phones map[string]*phone // by path
}

type phone struct {
	priv *ecdh.PrivateKey
	auth []byte
	path string
	url  string
}

type pushedTo struct {
	path             string
	Title, Body, URL string
	Tag, Lang        string
	Unread           int
	urgency          string
}

func (b *bench) withApp() *pushService {
	b.Helper()
	p := &pushService{got: make(chan pushedTo, 50), phones: map[string]*phone{}}
	p.code.Store(http.StatusCreated)
	p.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if code := int(p.code.Load()); code != http.StatusCreated {
			w.WriteHeader(code)
			return
		}
		m := pushedTo{path: r.URL.Path, urgency: r.Header.Get("Urgency")}
		if err := json.Unmarshal(p.phones[r.URL.Path].read(b.T, body), &m); err != nil {
			b.Errorf("payload: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		p.got <- m
	}))
	b.Cleanup(p.Close)
	b.srv.Push = webpush.Client{HTTP: p.Client(), Known: func(h string) bool { return "https://"+h == p.URL }}
	set, err := b.st.PortalSettings(context.Background())
	b.must(err)
	set.App = true
	set.PushKey, err = tenant.NewPushKey(b.srv.Box)
	b.must(err)
	b.must(b.st.SavePortalSettings(context.Background(), set))
	return p
}

func (p *pushService) phone(t *testing.T, name string) *phone {
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &phone{priv: priv, auth: make([]byte, 16), path: "/" + name, url: p.URL + "/" + name}
	rand.Read(f.auth)
	p.phones[f.path] = f
	return f
}

func (f *phone) form() url.Values {
	return url.Values{"endpoint": {f.url}, "p256dh": {base64.RawURLEncoding.EncodeToString(f.priv.PublicKey().Bytes())}, "auth": {base64.RawURLEncoding.EncodeToString(f.auth)}}
}

// read decrypts as a browser does.
func (f *phone) read(t *testing.T, body []byte) []byte {
	salt, from, sealed := body[:16], body[21:86], body[86:]
	pub, err := ecdh.P256().NewPublicKey(from)
	if err != nil {
		t.Error(err)
		return nil
	}
	shared, _ := f.priv.ECDH(pub)
	ikm, _ := hkdf.Key(sha256.New, shared, f.auth, "WebPush: info\x00"+string(f.priv.PublicKey().Bytes())+string(from), 32)
	key, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(key)
	aead, _ := cipher.NewGCM(block)
	plain, err := aead.Open(nil, nonce, sealed, nil)
	if err != nil {
		t.Error(err)
		return nil
	}
	return plain[:len(plain)-1]
}

func (p *pushService) next(t *testing.T) pushedTo {
	t.Helper()
	select {
	case m := <-p.got:
		return m
	case <-time.After(10 * time.Second):
		t.Fatal("no notification")
		return pushedTo{}
	}
}

func (p *pushService) quiet(t *testing.T, what string) {
	t.Helper()
	select {
	case m := <-p.got:
		t.Errorf("%s: %+v was sent", what, m)
	default:
	}
}

func (b *bench) account(id string) tenant.Account {
	b.Helper()
	a, err := b.st.ClientByID(context.Background(), id)
	b.must(err)
	return a
}

// stop suspends services of the inventory, as of now, and only those.
func (b *bench) stop(names ...string) {
	b.Helper()
	inv := inventory(b.start)
	for i := range inv.Services {
		for _, n := range names {
			if inv.Services[i].Name == n {
				inv.Services[i].Status, inv.Services[i].DueDate = core.StatusSuspended, b.now()
			}
		}
	}
	b.must(b.st.SaveInventory(context.Background(), inv))
	b.later(indexTTL)
}

func TestAppOff(t *testing.T) {
	b := newBench(t)
	alice := b.as("alice")
	for _, p := range []string{manifestPath, workerPath, scriptPath, iconPath + "180", appPath} {
		if code, _, _ := alice.get(p); code != 404 {
			t.Errorf("%s: %d", p, code)
		}
	}
	for _, p := range []string{"", "/choix", "/essai"} {
		if code, _, _ := alice.post(appPath+p, url.Values{}); code != 404 {
			t.Errorf("POST %s: %d", p, code)
		}
	}
	res, err := alice.c.Get(b.http.URL + "/compte")
	b.must(err)
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	lacks(t, "page", string(body), "<script", "webmanifest", appPath)
	lacks(t, "policy", res.Header.Get("Content-Security-Policy"), "script-src")
}

func TestAppInstalls(t *testing.T) {
	b := newBench(t)
	b.withApp()
	v := b.visitor()
	res, err := v.c.Get(b.http.URL + "/connexion")
	b.must(err)
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	contains(t, "sign-in", string(body), `rel="manifest"`, `rel="apple-touch-icon"`, `content="Chez Hébergeur"`)
	contains(t, "policy", res.Header.Get("Content-Security-Policy"), "default-src 'none'", "script-src 'self'", "manifest-src 'self'", "worker-src 'self'")
	lacks(t, "policy", res.Header.Get("Content-Security-Policy"), "unsafe", "connect-src")

	code, raw, _ := v.get(manifestPath)
	var man struct {
		Name, Display, Scope string
		StartURL             string `json:"start_url"`
		Icons                []struct{ Src, Sizes, Purpose string }
	}
	if err := json.Unmarshal([]byte(raw), &man); err != nil || code != 200 || man.Name != "Chez Hébergeur" || man.Display != "standalone" || man.StartURL != "/" || len(man.Icons) != 4 {
		t.Fatalf("manifest: %d %v %s", code, err, raw)
	}
	for _, i := range man.Icons {
		if code, data, _ := v.get(i.Src); code != 200 || !strings.HasPrefix(data, "\x89PNG") {
			t.Errorf("icon %s: %d", i.Src, code)
		}
	}
	for p, want := range map[string]int{iconPath + "180": 200, iconPath + badgeIcon: 200, iconPath + "9999": 404, iconPath + "x": 404, workerPath: 200, scriptPath: 200} {
		if code, _, _ := v.get(p); code != want {
			t.Errorf("%s: %d, want %d", p, code, want)
		}
	}
	_, body2, _ := b.as("alice").get(appPath)
	contains(t, "page", body2, `id="app-subscribe"`, "Sur l&#39;écran d&#39;accueil", `<script src="/app/app.js?v=`)
	lacks(t, "page", body2, "Appareils prévenus")
}

func TestPush(t *testing.T) {
	b := newBench(t)
	p := b.withApp()
	ctx := context.Background()
	news := func() { t.Helper(); b.must(b.srv.PushNews(ctx)) }
	alice, bob := b.as("alice"), b.as("bob")
	hers, his := p.phone(t, "alice"), p.phone(t, "bob")

	for name, f := range map[string]url.Values{"nothing": {}, "elsewhere": {"endpoint": {"https://127.0.0.1:1/x"}, "p256dh": hers.form()["p256dh"], "auth": hers.form()["auth"]}} {
		if _, body, _ := alice.post(appPath, f); !strings.Contains(body, "service de notification") || len(b.account("alice").Devices) != 0 {
			t.Errorf("%s: accepted", name)
		}
	}
	for who, f := range map[*visitor]*phone{alice: hers, bob: his} {
		if _, body, _ := who.post(appPath, f.form()); !strings.Contains(body, "Notifications activées") || !strings.Contains(body, "Activées ici") {
			t.Fatalf("turning on: %s", body)
		}
		if m := p.next(t); m.path != f.path || m.Title != "Chez Hébergeur" || m.Body != "Les notifications fonctionnent sur cet appareil." {
			t.Errorf("first one: %+v", m)
		}
	}
	news()
	p.quiet(t, "what is on the page already")

	// Each one hears of their own services, once.
	b.stop("mc-alice")
	news()
	if m := p.next(t); m.path != "/alice" || m.Body != "mc-alice est suspendu." || !strings.HasPrefix(m.URL, "/services/") || m.urgency != "high" || m.Unread == 0 || m.Tag == "" {
		t.Errorf("suspended: %+v", m)
	}
	news()
	p.quiet(t, "again")

	// Declined, then wanted again: what was missed stays on the page.
	alice.post(appPath+"/choix", url.Values{"kind": {tenant.MailNews}})
	b.stop()
	news()
	b.later(time.Minute)
	b.stop("mc-alice")
	news()
	p.quiet(t, "declined")
	alice.post(appPath+"/choix", url.Values{"kind": tenant.PushKinds})
	news()
	p.quiet(t, "missed while declined")
	if a := b.account("alice"); len(a.PushOff) != 0 {
		t.Errorf("declined: %v", a.PushOff)
	}

	// A service that is down is tried again later.
	p.code.Store(503)
	b.stop("mc-bob")
	if err := b.srv.PushNews(ctx); err == nil || strings.Contains(err.Error(), "/bob") {
		t.Errorf("service down: %v", err)
	}
	p.code.Store(201)
	news()
	if m := p.next(t); m.path != "/bob" || m.Body != "mc-bob est suspendu." {
		t.Errorf("after a failure: %+v", m)
	}

	// The test button, limited.
	for range 3 {
		alice.post(appPath+"/essai", nil)
		p.next(t)
	}
	if _, body, _ := alice.post(appPath+"/essai", nil); !strings.Contains(body, "Trop d&#39;essais") {
		t.Error("tests are not limited")
	}

	// Bob cannot remove the phone of Alice. An application removed from a phone is forgotten.
	id := b.account("alice").Devices[0].ID
	if code, _, _ := bob.post(appPath+"/retirer", url.Values{"device": {id}}); code != 404 || len(b.account("alice").Devices) != 1 {
		t.Errorf("removed by someone else: %d", code)
	}
	p.code.Store(410)
	b.stop("mc-alice", "mc-bob")
	b.later(time.Minute)
	bob.post(appPath+"/essai", nil)
	for range 100 {
		if len(b.account("bob").Devices) == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(b.account("bob").Devices) != 0 {
		t.Error("a device that left is still there")
	}
	p.code.Store(201)
	alice = b.as("alice")
	alice.post(appPath+"/retirer", url.Values{"device": {id}})
	if len(b.account("alice").Devices) != 0 {
		t.Error("not removed")
	}
}

func TestPushSumsUp(t *testing.T) {
	b := newBench(t)
	p := b.withApp()
	inv := inventory(b.now())
	for i := range 5 {
		inv.Services = append(inv.Services, core.Service{Ref: ref("clientxcms", "9"+string(rune('0'+i))), CustomerID: "1", Name: "extra", Status: core.StatusActive, DueDate: b.now().AddDate(0, 0, 40)})
	}
	b.must(b.st.SaveInventory(context.Background(), inv))
	alice := b.as("alice")
	alice.post(appPath, p.phone(t, "alice").form())
	p.next(t)
	for i := range inv.Services {
		if inv.Services[i].Name == "extra" {
			inv.Services[i].Status = core.StatusSuspended
		}
	}
	b.must(b.st.SaveInventory(context.Background(), inv))
	b.later(indexTTL)
	b.must(b.srv.PushNews(context.Background()))
	if m := p.next(t); m.Body != "5 nouvelles notifications." || m.URL != "/notifications" {
		t.Errorf("%+v", m)
	}
	p.quiet(t, "one by one too")
}

// Whoever leaves, or lost the account, is no longer told.
func TestPushStopsWithTheSignIn(t *testing.T) {
	b := newBench(t)
	p := b.withApp()
	ctx := context.Background()
	phone, thief := b.as("alice"), b.as("alice")
	mine, stolen := p.phone(t, "mine"), p.phone(t, "stolen")
	phone.post(appPath, mine.form())
	thief.post(appPath, stolen.form())
	p.next(t)
	p.next(t)

	// The one that changes the password goes on, the other is silent.
	const other = "another long password"
	phone.post("/compte/mot-de-passe", url.Values{"current": {password}, "new": {other}, "again": {other}})
	phone.get("/")
	b.stop("mc-alice")
	b.must(b.srv.PushNews(ctx))
	if m := p.next(t); m.path != "/mine" {
		t.Errorf("sent to %s", m.path)
	}
	p.quiet(t, "after a new password")
	_, body, _ := phone.get(appPath)
	lacks(t, "devices", body, "En pause")
	if l := b.account("alice").Devices; len(l) != 1 || l[0].Endpoint != mine.url {
		t.Errorf("devices after a new password: %+v", l)
	}

	// A password given by the hoster silences it until its owner is back.
	b.must(b.st.SetClientPassword(ctx, "alice", passwordHash(t)))
	if a := b.account("alice"); a.Devices[0].Trusted(tenant.Settings{}, a) {
		t.Error("still trusted")
	}
	b.stop()
	b.later(time.Minute)
	b.stop("mc-alice")
	b.must(b.srv.PushNews(ctx))
	p.quiet(t, "after a password given by the hoster")
	phone.login("alice@example.net", password)
	b.must(b.srv.PushNews(ctx))
	if m := p.next(t); m.path != "/mine" {
		t.Errorf("sent to %s", m.path)
	}

	// Signing out stops them there.
	phone.post("/deconnexion", url.Values{})
	for _, d := range b.account("alice").Devices {
		if d.Endpoint == mine.url {
			t.Error("still told after signing out")
		}
	}

	// So does losing the access.
	bob := b.as("bob")
	bob.post(appPath, p.phone(t, "bob").form())
	p.next(t)
	b.must(b.st.RevokeClientAccess(ctx, "access-bob", b.now()))
	b.stop("mc-bob")
	b.must(b.srv.PushNews(ctx))
	p.quiet(t, "without an access")
}

func TestPushSignIn(t *testing.T) {
	b := newBench(t)
	p := b.withApp()
	set, err := b.st.PortalSettings(context.Background())
	b.must(err)
	set.Security = true
	b.must(b.st.SavePortalSettings(context.Background(), set))
	as := func(agent string) *visitor {
		v := b.visitor()
		v.do("POST", "/connexion", url.Values{"email": {"alice@example.net"}, "password": {password}}, func(r *http.Request) { r.Header.Set("User-Agent", agent) })
		return v
	}
	as("Mozilla/5.0 (iPhone) Safari/604.1").post(appPath, p.phone(t, "alice").form())
	p.next(t)
	as("Mozilla/5.0 (Windows NT 10.0) Firefox/140.0")
	if m := p.next(t); m.Body != "Connexion à votre compte depuis un nouvel appareil : Firefox, Windows." || m.URL != "/securite" {
		t.Errorf("%+v", m)
	}
}

// Without the key shared with the console, the page says so and nothing breaks.
func TestPushWithoutKey(t *testing.T) {
	b := newBench(t)
	b.withApp()
	b.srv.Box = nil
	code, body, _ := b.as("alice").get(appPath)
	if code != 200 || !strings.Contains(body, "ne sont pas disponibles") || strings.Contains(body, "app-subscribe") {
		t.Errorf("%d %s", code, body)
	}
}
