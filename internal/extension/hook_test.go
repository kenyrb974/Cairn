package extension

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

func TestWebhookReceived(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("", perms(PermWebhook), func(m *Manifest) { m.Webhooks = []HookDecl{{"shop", "The shop"}, {"other", "Another"}} })
	send := func(name, token, body string) error {
		return b.sup.Hook(t.Context(), probeID, token, protocol.WebhookParams{Name: name, Body: body, Headers: map[string]string{"x-a": "1"}})
	}

	if err := send("shop", "", "x"); !errors.Is(err, ErrNoHook) {
		t.Errorf("before the address exists: %v", err)
	}
	if _, err := b.a.NewHook(t.Context(), "keny", probeID, "nope"); err == nil {
		t.Error("an address the manifest does not have")
	}
	old, err := b.a.NewHook(t.Context(), "keny", probeID, "shop")
	if err != nil {
		t.Fatal(err)
	}
	token, err := b.a.NewHook(t.Context(), "keny", probeID, "shop")
	if err != nil {
		t.Fatal(err)
	}
	if err := send("shop", token, "bonjour"); err != nil {
		t.Fatal(err)
	}
	var got protocol.WebhookParams
	raw, err := b.st.ExtensionData(t.Context(), probeID, "hook")
	if err != nil || json.Unmarshal(raw, &got) != nil || got.Name != "shop" || got.Body != "bonjour" || got.Headers["x-a"] != "1" {
		t.Errorf("received %s, %v", raw, err)
	}
	for what, err := range map[string]error{
		"replaced":       send("shop", old, "x"),
		"other address":  send("other", token, "x"),
		"wrong":          send("shop", token+"x", "x"),
		"unknown name":   send("nope", token, "x"),
		"no such target": b.sup.Hook(t.Context(), "org.cairn.nothing", token, protocol.WebhookParams{Name: "shop"}),
	} {
		if !errors.Is(err, ErrNoHook) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if err := send("shop", token, "refuse"); err == nil || errors.Is(err, ErrNoHook) {
		t.Errorf("the extension refused, the sender must know: %v", err)
	}

	e, err := b.st.ExtensionByID(t.Context(), probeID)
	if err != nil || strings.Contains(e.Hooks["shop"], token) || len(e.Hooks["shop"]) != 64 {
		t.Errorf("the store holds %q", e.Hooks["shop"])
	}
	events, err := b.st.ListAudit(t.Context(), store.AuditFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if log, _ := json.Marshal(events); !strings.Contains(string(log), "extension.webhook") || strings.Contains(string(log), token) {
		t.Error("the audit log misses the address, or holds its secret")
	}

	if err := b.a.Disable(t.Context(), "keny", probeID); err != nil {
		t.Fatal(err)
	}
	b.waitState(probeID, StateDisabled)
	if err := send("shop", token, "x"); !errors.Is(err, ErrNotRunning) {
		t.Errorf("stopped: %v", err)
	}
	if err := b.a.RemoveHook(t.Context(), "keny", probeID, "shop"); err != nil {
		t.Fatal(err)
	}
	if err := send("shop", token, "x"); !errors.Is(err, ErrNoHook) {
		t.Errorf("closed: %v", err)
	}
}

func TestHookHeaders(t *testing.T) {
	got := HookHeaders(map[string][]string{"Content-Type": {"application/json"}, "X-Hub-Signature-256": {"sha256=1"}, "Stripe-Signature": {"t=1"}, "Webhook-Id": {"a"},
		"Authorization": {"Bearer x"}, "Cookie": {"a=b"}, "X-Forwarded-For": {"10.0.0.1"}, "X-Real-Ip": {"10.0.0.1"}, "Accept": {"*/*"}, "X-Bad": {"\xff"}})
	if len(got) != 4 || got["x-hub-signature-256"] != "sha256=1" || got["stripe-signature"] != "t=1" {
		t.Errorf("%v", got)
	}
}

func TestEventsBetweenExtensions(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	const topic = probeID + ":order.paid"
	listen := func(m *Manifest) { m.Events = []string{topic} }
	b.running("", perms(PermPublish, PermInfra), func(m *Manifest) { m.Publishes = []string{"order.paid"} })
	b.running("", id("org.cairn.friend"), perms(PermEvents, PermInfra, PermIssues), listen)
	b.running("", id("org.cairn.blind"), perms(PermEvents, PermIssues), listen)
	b.running("", id("org.cairn.deaf"), perms(PermEvents, PermInfra), func(m *Manifest) { m.Events = []string{probeID + ":order.lost"} })

	for params, want := range map[string]string{
		`{"event":"order.lost","data":1}`:                                           "-32602",
		`{"event":"order.paid","data":"` + strings.Repeat("x", maxPublished) + `"}`: "-32004",
	} {
		if got := b.ask(probeID, "call", "events.publish "+params); !strings.Contains(got, want) {
			t.Errorf("%.40s: %s", params, got)
		}
	}
	if got := b.ask("org.cairn.friend", "call", `events.publish {"event":"order.paid"}`); !strings.Contains(got, "-32002") {
		t.Errorf("without the permission: %s", got)
	}
	if got := b.ask(probeID, "call", `events.publish {"event":"order.paid","data":{"total":12}}`); !strings.HasPrefix(got, "ok") {
		t.Fatal(got)
	}
	for range 2 { // told again after a restart, say
		if got := b.ask(probeID, "call", `events.publish {"event":"order.paid","id":"order-1","data":{"total":12}}`); !strings.HasPrefix(got, "ok") {
			t.Fatal(got)
		}
	}
	var e protocol.Event
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if raw, err := b.st.ExtensionData(t.Context(), "org.cairn.friend", "event:"+topic); err == nil {
			if err := json.Unmarshal(raw, &e); err != nil {
				t.Fatal(err)
			}
			break
		}
		if time.Now().After(end) {
			t.Fatal("the event did not arrive")
		}
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if n, _ := b.st.CountEvents(t.Context(), "org.cairn.friend", store.EventDone); n == 2 {
			break
		} else if n > 2 || time.Now().After(end) {
			t.Fatalf("%d events, want 2", n)
		}
	}
	if e.Source != probeID || string(e.Data) != `{"total":12}` || e.ID == "" {
		t.Errorf("%+v", e)
	}
	// It reads less than the sender: the data must not reach it that way.
	for _, x := range []string{"org.cairn.blind", "org.cairn.deaf"} {
		if keys, err := b.st.ExtensionKeys(t.Context(), x, "event:", 10); err != nil || len(keys) > 0 {
			t.Errorf("%s received %v, %v", x, keys, err)
		}
	}
	if lines, err := ReadLog(b.a.Dir, "org.cairn.blind", 50); err != nil || !strings.Contains(strings.Join(lines, "\n"), "non reçu") {
		t.Errorf("nothing explains it: %v, %v", lines, err)
	}
}
