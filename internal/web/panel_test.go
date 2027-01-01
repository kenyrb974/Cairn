package web

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPanelGatewayIsOptInAndHasSeparateCredential(t *testing.T) {
	key := strings.Repeat("x", 40)
	for _, tc := range []struct {
		name    string
		gateway *PanelGateway
		token   string
		status  int
	}{
		{"disabled", nil, key, 404},
		{"short-key", &PanelGateway{Key: "short", Source: "gaming", CustomerSource: "billing:gaming", Extension: "org.example.connect"}, "short", 404},
		{"anonymous", &PanelGateway{Key: key, Source: "gaming", CustomerSource: "billing:gaming", Extension: "org.example.connect"}, "", 401},
		{"wrong-key", &PanelGateway{Key: key, Source: "gaming", CustomerSource: "billing:gaming", Extension: "org.example.connect"}, strings.Repeat("z", 40), 401},
		{"authenticated-but-unavailable", &PanelGateway{Key: key, Source: "gaming", CustomerSource: "billing:gaming", Extension: "org.example.connect"}, key, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{PanelGateway: tc.gateway}
			r := httptest.NewRequest("POST", "/internal/panel/v1/extension", strings.NewReader("{}"))
			r.Header.Set("Authorization", "Bearer "+tc.token)
			w := httptest.NewRecorder()
			s.panelGateway(w, r)
			if w.Code != tc.status {
				t.Fatalf("status %d, want %d", w.Code, tc.status)
			}
			if strings.Contains(w.Body.String(), key) {
				t.Fatal("gateway credential leaked")
			}
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("response can be cached")
			}
		})
	}
}
