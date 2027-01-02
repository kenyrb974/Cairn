package cli

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kenyrb974/cairn/internal/config"
)

// A proxy, a maintenance page or a wrong address may answer JSON that is no
// list. Taken for an empty one, every server of the park would be gone.
func TestAnAnswerWithoutAListIsAnError(t *testing.T) {
	for _, body := range []string{`{}`, `{"status":"ok"}`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
		}))
		defer srv.Close()
		for typ, token := range map[string]string{"pterodactyl": "t", "pelican": "t", "clientxcms": "t", "whmcs": "t", "paymenter": "t",
			"fossbilling": "t", "pufferpanel": "t", "powerdns": "t", "pterodactyl-backups": "t", "pufferpanel-backups": "t", "proxmox": "a@pam!b=c", "pbs": "a@pam!b:c"} {
			c, err := buildCollector(config.Source{Name: "x", Type: typ, URL: srv.URL, Token: token, ClientToken: "c", Identifier: "i"})
			if err != nil {
				t.Errorf("%s: %v", typ, err)
				continue
			}
			if p, err := c.Collect(t.Context()); err == nil {
				t.Errorf("%s takes %s for an empty park: %+v", typ, body, p)
			}
		}
	}
}
