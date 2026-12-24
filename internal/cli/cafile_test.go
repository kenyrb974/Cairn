package cli

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/config"
)

// newPrivateCA returns the PEM of a new CA and a certificate it signed
// for ip only.
func newPrivateCA(t *testing.T, ip string) ([]byte, tls.Certificate) {
	t.Helper()
	newKey := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	sign := func(tpl, parent *x509.Certificate, pub *ecdsa.PublicKey, key *ecdsa.PrivateKey) []byte {
		tpl.NotBefore, tpl.NotAfter = time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
		der, err := x509.CreateCertificate(rand.Reader, tpl, parent, pub, key)
		if err != nil {
			t.Fatal(err)
		}
		return der
	}
	caKey, leafKey := newKey(), newKey()
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "cairn test CA"},
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER := sign(ca, ca, &caKey.PublicKey, caKey)
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "panel"},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.ParseIP(ip)},
	}
	leafDER := sign(leaf, ca, &leafKey.PublicKey, caKey)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
		tls.Certificate{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}
}

// startPanel serves an empty panel over TLS and returns its URL and the
// path of its CA.
func startPanel(t *testing.T, certIP string) (url, caFile string) {
	t.Helper()
	caPEM, cert := newPrivateCA(t, certIP)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"data":[]}`))
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // refused handshakes are expected
	srv.StartTLS()
	t.Cleanup(srv.Close)
	caFile = filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	return srv.URL, caFile
}

// The ca_file of the configuration must reach every panel source, and
// must not weaken certificate verification.
func TestPanelSourcesHonourCAFile(t *testing.T) {
	url, ca := startPanel(t, "127.0.0.1")
	_, otherCA := startPanel(t, "127.0.0.1")
	wrongIPURL, wrongIPCA := startPanel(t, "192.0.2.1")

	for _, typ := range []string{"pterodactyl", "pelican", "pterodactyl-backups", "pelican-backups"} {
		t.Run(typ, func(t *testing.T) {
			collect := func(url, caFile string) error {
				cs, err := buildCollectors(&config.Config{Sources: []config.Source{
					{Name: "eu", Type: typ, URL: url, Token: "test-token", CAFile: caFile},
				}})
				if err != nil {
					t.Fatal(err)
				}
				_, err = cs[0].Collect(context.Background())
				return err
			}
			if err := collect(url, ca); err != nil {
				t.Errorf("with ca_file: %v", err)
			}
			var unknown x509.UnknownAuthorityError
			if err := collect(url, ""); !errors.As(err, &unknown) {
				t.Errorf("without ca_file: err = %v, want unknown authority", err)
			}
			if err := collect(url, otherCA); !errors.As(err, &unknown) {
				t.Errorf("with another CA: err = %v, want unknown authority", err)
			}
			var host x509.HostnameError
			if err := collect(wrongIPURL, wrongIPCA); !errors.As(err, &host) {
				t.Errorf("certificate for another IP: err = %v, want hostname error", err)
			}
		})
	}
}
