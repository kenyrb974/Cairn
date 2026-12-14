package gdrive

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

func testKey(t *testing.T) (*rsa.PrivateKey, string) {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	js, _ := json.Marshal(map[string]string{
		"type": "service_account", "client_email": "cairn@demo.iam.gserviceaccount.com",
		"private_key": string(pemKey), "private_key_id": "kid1", "token_uri": "https://evil.example/token",
	})
	return k, string(js)
}

func TestCollectWalksFoldersWithServiceAccount(t *testing.T) {
	key, js := testKey(t)
	tokens := 0
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		tokens++
		r.ParseForm()
		if r.Form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
			t.Errorf("grant_type = %q", r.Form.Get("grant_type"))
		}
		checkJWT(t, &key.PublicKey, r.Form.Get("assertion"))
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"access_token":"ya29.test","expires_in":3599,"token_type":"Bearer"}`))
	})
	mux.HandleFunc("GET /drive/v3/files", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ya29.test" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		q := r.URL.Query()
		if q.Get("supportsAllDrives") != "true" || q.Get("corpora") != "drive" || q.Get("driveId") != "0AShared" {
			t.Errorf("query = %v", q)
		}
		var file string
		switch {
		case strings.HasPrefix(q.Get("q"), "'1AbCfolderRoot' in parents") && q.Get("pageToken") == "":
			file = "files_root.json"
		case strings.HasPrefix(q.Get("q"), "'1AbCfolderRoot' in parents") && q.Get("pageToken") == "page-2":
			file = "files_root_page2.json"
		case strings.HasPrefix(q.Get("q"), "'1AbCfolderPve' in parents"):
			file = "files_pve.json"
		default:
			t.Errorf("unexpected query %v", q)
			http.NotFound(w, r)
			return
		}
		b, _ := os.ReadFile(filepath.Join("../../testdata/gdrive", file))
		w.Write(b)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	a, err := New(Options{Name: "drive", BaseURL: srv.URL, Folder: "1AbCfolderRoot", Drive: "0AShared", Key: js, Link: "pve"})
	if err != nil {
		t.Fatal(err)
	}
	a.WithClient(httpx.New(nil)).WithTokenURL(srv.URL + "/token")
	p, err := a.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if tokens != 1 {
		t.Errorf("token requests = %d, want 1 (cached)", tokens)
	}
	if len(p.Backups) != 3 {
		t.Fatalf("backups = %+v", p.Backups)
	}
	byName := map[string]core.Backup{}
	for _, b := range p.Backups {
		byName[b.Name] = b
	}
	vm := byName["vzdump-qemu-100-2026_12_14-03_00_02.vma.zst"]
	if vm.Location != "pve" || vm.Size != 3221225472 || vm.Hint.ID != "100" || vm.Hint.Instance != "pve" || vm.Ref.ID != "1AbCvz100" {
		t.Errorf("vm backup = %+v", vm)
	}
	if byName["www-2026-12-13.sql.gz"].Location != "" {
		t.Errorf("root file = %+v", byName["www-2026-12-13.sql.gz"])
	}
}

func checkJWT(t *testing.T, pub *rsa.PublicKey, jwt string) {
	t.Helper()
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt = %q", jwt)
	}
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig); err != nil {
		t.Fatalf("bad signature: %v", err)
	}
	var c struct {
		Iss, Scope, Aud string
		Iat, Exp        int64
	}
	raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
	json.Unmarshal(raw, &c)
	if c.Iss != "cairn@demo.iam.gserviceaccount.com" || c.Scope != Scope || c.Aud != TokenURL || c.Exp-c.Iat != 3600 {
		t.Errorf("claims = %+v", c)
	}
	if time.Since(time.Unix(c.Iat, 0)) > time.Minute {
		t.Errorf("iat too old")
	}
}

func TestRejectsBadKeys(t *testing.T) {
	for name, key := range map[string]string{
		"not json":     "{nope",
		"user oauth":   `{"type":"authorized_user","client_email":"a@b","private_key":"x"}`,
		"missing file": "/does/not/exist.json",
	} {
		if _, err := New(Options{Name: "d", Folder: "f", Key: key}); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestKeyFromFile(t *testing.T) {
	_, js := testKey(t)
	p := filepath.Join(t.TempDir(), "sa.json")
	os.WriteFile(p, []byte(js), 0o600)
	if _, err := New(Options{Name: "d", Folder: "f", Key: p}); err != nil {
		t.Fatal(err)
	}
}

func TestTokenErrorHidesAssertion(t *testing.T) {
	_, js := testKey(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":"invalid_grant"}`))
	}))
	defer srv.Close()
	a, _ := New(Options{Name: "d", BaseURL: srv.URL, Folder: "f", Key: js})
	a.WithClient(httpx.New(nil)).WithTokenURL(srv.URL + "/token")
	_, err := a.Collect(context.Background())
	if err == nil || !strings.Contains(err.Error(), "HTTP 400") || strings.Contains(err.Error(), "eyJ") {
		t.Fatalf("err = %v", err)
	}
}
