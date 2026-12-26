package s3

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// Example "GET Bucket (List Objects)" of the AWS Signature Version 4
// documentation (sig-v4-header-based-auth).
func TestSignatureMatchesAWSExample(t *testing.T) {
	req, _ := http.NewRequest("GET", "https://examplebucket.s3.amazonaws.com/?max-keys=2&prefix=J", nil)
	req.Header.Set("x-amz-date", "20130524T000000Z")
	req.Header.Set("x-amz-content-sha256", emptySHA256)
	got := authorization(req, "AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "us-east-1",
		time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC))
	want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request,SignedHeaders=host;x-amz-content-sha256;x-amz-date,Signature=34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7"
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestCollectPaginatesAndSigns(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method %s", r.Method)
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=AK/") {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		if r.URL.Path != "/backups" || r.URL.Query().Get("list-type") != "2" || r.URL.Query().Get("prefix") != "cairn/" {
			t.Errorf("url = %s", r.URL)
		}
		calls = append(calls, r.URL.Query().Get("continuation-token"))
		file := "list_page1.xml"
		if r.URL.Query().Get("continuation-token") != "" {
			file = "list_page2.xml"
		}
		b, err := os.ReadFile("../../testdata/s3/" + file)
		if err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/xml")
		w.Write(b)
	}))
	defer srv.Close()
	a, err := New(Options{Name: "b2", Endpoint: srv.URL, Bucket: "backups", Prefix: "cairn/", Region: "eu-central-003", AccessKey: "AK", SecretKey: "SK", Link: "pve"})
	if err != nil {
		t.Fatal(err)
	}
	a.WithClient(httpx.New(nil))
	p, err := a.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || calls[1] != "1ueGcxLPRx1Tr/XYExHnhbYLgveDs2J/wm36Hy4vbOwM=" {
		t.Fatalf("calls = %q", calls)
	}
	if len(p.Backups) != 3 {
		t.Fatalf("backups = %+v", p.Backups)
	}
	b := p.Backups[0]
	if b.Size != 2147483648 || b.Location != "backups/cairn/pve" || b.Hint.Kind != core.HintVMID || b.Hint.ID != "101" || b.Hint.Instance != "pve" {
		t.Errorf("first = %+v", b)
	}
	if !b.CreatedAt.Equal(time.Date(2026, 12, 14, 3, 12, 40, 0, time.UTC)) {
		t.Errorf("date = %v", b.CreatedAt)
	}
	if h := p.Backups[1].Hint; h.Kind != core.HintServerUUID || h.ID != "7f6c2a4e-3b1d-4c5e-9a8f-0123456789ab" {
		t.Errorf("wings hint = %+v", h)
	}
}

func TestVirtualHostURL(t *testing.T) {
	a, err := New(Options{Name: "s", Endpoint: "https://s3.fr-par.scw.cloud", Bucket: "b", Virtual: true})
	if err != nil {
		t.Fatal(err)
	}
	if a.base.String() != "https://b.s3.fr-par.scw.cloud/" {
		t.Fatalf("base = %s", a.base)
	}
}

func TestAccessDeniedIsReported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`<Error><Code>AccessDenied</Code></Error>`))
	}))
	defer srv.Close()
	a, _ := New(Options{Name: "s", Endpoint: srv.URL, Bucket: "b", AccessKey: "AK", SecretKey: "SECRETVALUE"})
	_, err := a.Collect(context.Background())
	if err == nil || !strings.Contains(err.Error(), "403") || strings.Contains(err.Error(), "SECRETVALUE") {
		t.Fatalf("err = %v", err)
	}
}

// The first answer comes from a real Garage server, the second follows the
// documentation of Amazon S3.
func TestWrongRegion(t *testing.T) {
	for code, body := range map[int]string{
		400: `<?xml version="1.0" encoding="UTF-8"?><Error><Code>AuthorizationHeaderMalformed</Code><Message>Authorization header malformed, unexpected scope: 20261226/us-east-1/s3/aws4_request</Message><Resource>/b</Resource><Region>garage</Region></Error>`,
		301: `<Error><Code>PermanentRedirect</Code><Bucket>b</Bucket></Error>`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
			w.Write([]byte(body))
		}))
		a, _ := New(Options{Name: "s", Endpoint: srv.URL, Bucket: "b", AccessKey: "AK", SecretKey: "x"})
		if _, err := a.Collect(context.Background()); !errors.Is(err, ErrRegion) {
			t.Errorf("%d: %v", code, err)
		}
		srv.Close()
	}
}
