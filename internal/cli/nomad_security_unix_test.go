//go:build unix

package cli

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func TestNomadSecuritySettingsStayEnabled(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SORTIE_NOMAD_TLS_DIR", "")
	t.Setenv("SORTIE_NOMAD_TOKEN_FILE", "token")
	if _, err := startNomadSecurity(dir); err == nil {
		t.Fatal("accepted ACLs over plaintext")
	}
	want := nomadSecurity{TLSDir: t.TempDir(), TokenFile: filepath.Join(dir, "token")}
	if err := want.save(dir); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SORTIE_NOMAD_TOKEN_FILE", "")
	got, err := startNomadSecurity(dir)
	if err != nil || got != want {
		t.Fatalf("saved configuration was not retained: %+v (%v)", got, err)
	}
	t.Setenv("SORTIE_NOMAD_TLS_DIR", t.TempDir())
	if _, err := startNomadSecurity(dir); err == nil {
		t.Fatal("accepted TLS settings that conflict with the saved cluster")
	}
}

// Nomad's agent configuration is HCL 1: "$${" and "%%{" are literal there, and "${" starts an
// interpolation that hides the closing quote.
func TestNomadTLSPathsSurviveHCL(t *testing.T) {
	config := nomadSecurity{TLSDir: "/tls/a${b%{c"}.hcl()
	if want := `ca_file = "/tls/a\u0024{b%{c/ca.pem"`; !strings.Contains(config, want) {
		t.Fatalf("config %s lacks %s", config, want)
	}
}

func TestNomadHTTPSVerifiesServerAndScopesACLToken(t *testing.T) {
	dir := t.TempDir()
	ca := nomadTestCertificate(t, dir, "ca", nil, nil, 1)
	serverCert := nomadTestCertificate(t, dir, "server", ca.Leaf, ca.PrivateKey, 2)
	nomadTestCertificate(t, dir, "cli", ca.Leaf, ca.PrivateKey, 3)
	otherCert := nomadTestCertificate(t, dir, "other", ca.Leaf, ca.PrivateKey, 4)
	tokenFile := filepath.Join(dir, "token")
	const token = "04b49fa9-6f69-47c8-a95a-ff3bae202092"
	if err := os.WriteFile(tokenFile, []byte(token+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(tokenFile, 0644); err != nil {
		t.Fatal(err)
	}
	config := nomadSecurity{TLSDir: dir, TokenFile: tokenFile}
	if _, err := config.client(nil); err == nil || strings.Contains(err.Error(), token) {
		t.Fatalf("unsafe token file returned %v", err)
	}
	if err := os.Chmod(tokenFile, 0600); err != nil {
		t.Fatal(err)
	}
	client, err := config.client(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	pool := x509.NewCertPool()
	pool.AddCert(ca.Leaf)
	for _, tc := range []struct {
		name string
		cert tls.Certificate
		want bool
	}{
		{"configured certificate", serverCert, true},
		{"different certificate signed by the same CA", otherCert, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-Nomad-Token") != token || len(r.TLS.PeerCertificates) != 1 || r.TLS.PeerCertificates[0].Subject.CommonName != "cli" {
					t.Error("request did not authenticate with the configured token and CLI certificate")
				}
				fmt.Fprintln(w, "{}")
			}))
			srv.TLS = &tls.Config{Certificates: []tls.Certificate{tc.cert}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert}
			srv.StartTLS()
			defer srv.Close()
			tr := client.Transport.(*secureNomadTransport)
			tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
			}
			if err := nomadReadAPI(t.Context(), client, "agent/self", nil); (err == nil) != tc.want {
				t.Fatalf("HTTPS request returned %v", err)
			}
			req, err := http.NewRequestWithContext(t.Context(), "GET", "https://127.0.0.1:4647/v1/nodes", nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tr.RoundTrip(req); err == nil {
				t.Fatal("transport accepted another destination")
			}
		})
	}
}

// A running server ignores the token of a new ACL setting, so start would report success without ACLs.
func TestNomadStartRefusesNewSecurityOnRunningServer(t *testing.T) {
	store := session.Store{Dir: t.TempDir()}
	dir, certs := filepath.Join(store.Dir, "nomad"), t.TempDir()
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	ca := nomadTestCertificate(t, certs, "ca", nil, nil, 1)
	nomadTestCertificate(t, certs, "server", ca.Leaf, ca.PrivateKey, 2)
	nomadTestCertificate(t, certs, "cli", ca.Leaf, ca.PrivateKey, 3)
	if err := (nomadSecurity{TLSDir: certs}).save(dir); err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(certs, "token")
	copyTestWrite(t, token, "04b49fa9-6f69-47c8-a95a-ff3bae202092", 0600)
	t.Setenv("SORTIE_NOMAD_TLS_DIR", "")
	t.Setenv("SORTIE_NOMAD_TOKEN_FILE", token)
	lease, err := os.Create(filepath.Join(dir, "lease"))
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	if err := syscall.Flock(int(lease.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	a := App{Store: store, Out: io.Discard, Err: io.Discard}
	if err := a.ensureNomad(t.Context(), "127.0.0.1"); err == nil || !strings.Contains(err.Error(), "SORTIE_NOMAD_TOKEN_FILE") {
		t.Fatalf("start with a new token file: %v", err)
	}
}

func nomadTestCertificate(t *testing.T, dir, name string, issuer *x509.Certificate, signer any, serial int64) tls.Certificate {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		BasicConstraintsValid: true, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	tmpl.Subject.CommonName = name
	if name == "server" {
		tmpl.DNSNames = []string{"server.global.nomad"}
	}
	if issuer == nil {
		tmpl.IsCA = true
		tmpl.KeyUsage = x509.KeyUsageCertSign
		issuer, signer = tmpl, key
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, issuer, pub, signer)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(filepath.Join(dir, name+".pem"), certPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+"-key.pem"), keyPEM, 0600); err != nil {
		t.Fatal(err)
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}
