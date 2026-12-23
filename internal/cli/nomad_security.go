package cli

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/textbound"
)

const nomadHTTPS = "https://127.0.0.1:4646"

var nomadUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type nomadSecurity struct {
	TLSDir    string
	TokenFile string
}

func readNomadSecurity(dir string) (nomadSecurity, error) {
	var config nomadSecurity
	f, err := textbound.OpenNoFollowRegular(filepath.Join(dir, "security.json"))
	if errors.Is(err, os.ErrNotExist) {
		return config, nil
	}
	if err != nil {
		return config, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 16385))
	if err != nil {
		return config, err
	}
	if len(data) > 16384 {
		return config, errors.New("managed Nomad security configuration exceeds size limit")
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return config, err
	}
	if !filepath.IsAbs(config.TLSDir) || (config.TokenFile != "" && !filepath.IsAbs(config.TokenFile)) {
		return config, errors.New("invalid saved managed Nomad security configuration")
	}
	return config, nil
}

func startNomadSecurity(dir string) (nomadSecurity, error) {
	s, err := readNomadSecurity(dir)
	if err != nil {
		return s, err
	}
	applyPath := func(key, value string, dest *string) error {
		if value = strings.Trim(value, " \t\r\n"); value == "" {
			return nil
		}
		abs, err := filepath.Abs(value)
		if err != nil {
			return err
		}
		if *dest != "" && *dest != abs {
			return fmt.Errorf("%s differs from the saved managed Nomad configuration", key)
		}
		*dest = abs
		return nil
	}
	if err := applyPath("SORTIE_NOMAD_TLS_DIR", os.Getenv("SORTIE_NOMAD_TLS_DIR"), &s.TLSDir); err != nil {
		return s, err
	}
	if err := applyPath("SORTIE_NOMAD_TOKEN_FILE", os.Getenv("SORTIE_NOMAD_TOKEN_FILE"), &s.TokenFile); err != nil {
		return s, err
	}
	if s.TokenFile != "" && s.TLSDir == "" {
		return s, errors.New("managed Nomad ACLs require SORTIE_NOMAD_TLS_DIR")
	}
	return s, nil
}

func (s nomadSecurity) save(dir string) error {
	previous, err := readNomadSecurity(dir)
	if err != nil || s == previous {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".security-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(s)
	if err == nil {
		err = tmp.Sync()
	}
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, "security.json")); err != nil {
		return err
	}
	return textbound.SyncDir(dir)
}

func (s nomadSecurity) address() string {
	if s.TLSDir != "" {
		return nomadHTTPS
	}
	return nomadHTTP
}

func (s nomadSecurity) hcl() string {
	if s.TLSDir == "" {
		return ""
	}
	// HCL processes template escapes inside quoted strings.
	quote := func(name string) string {
		p := filepath.Join(s.TLSDir, name)
		quoted, _ := json.Marshal(strings.NewReplacer("${", "$${", "%{", "%%{").Replace(p))
		return string(quoted)
	}
	config := fmt.Sprintf(`tls {
  http = true
  rpc = true
  ca_file = %s
  cert_file = %s
  key_file = %s
  verify_server_hostname = true
  verify_https_client = true
}
`, quote("ca.pem"), quote("server.pem"), quote("server-key.pem"))
	if s.TokenFile != "" {
		config += "acl {\n  enabled = true\n}\n"
	}
	return config
}

type secureNomadTransport struct {
	*http.Transport
	token string
}

func (t *secureNomadTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" || req.URL.Host != "127.0.0.1:4646" {
		return nil, errors.New("unexpected managed Nomad HTTPS destination")
	}
	if t.token != "" {
		req = req.Clone(req.Context())
		req.Header.Set("X-Nomad-Token", t.token)
	}
	return t.Transport.RoundTrip(req)
}

func (s nomadSecurity) client(plain *http.Client) (*http.Client, error) {
	if s.TLSDir == "" {
		if s.TokenFile != "" {
			return nil, errors.New("managed Nomad ACLs require TLS")
		}
		return plain, nil
	}
	ca, err := readLocalFile(filepath.Join(s.TLSDir, "ca.pem"))
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("managed Nomad CA file contains no certificates")
	}
	pair := func(role string) (tls.Certificate, error) {
		cert, err := readLocalFile(filepath.Join(s.TLSDir, role+".pem"))
		if err != nil {
			return tls.Certificate{}, err
		}
		key, err := readNomadSecret(filepath.Join(s.TLSDir, role+"-key.pem"), maxProfileFileBytes)
		if err != nil {
			return tls.Certificate{}, err
		}
		return tls.X509KeyPair(cert, key)
	}
	server, err := pair("server")
	if err != nil {
		return nil, fmt.Errorf("managed Nomad server certificate: %w", err)
	}
	if err := server.Leaf.VerifyHostname("server.global.nomad"); err != nil {
		return nil, fmt.Errorf("managed Nomad server certificate: %w", err)
	}
	if err := verifyNomadCertificate(server, pool, x509.VerifyOptions{DNSName: "127.0.0.1"}); err != nil {
		return nil, fmt.Errorf("managed Nomad server certificate: %w", err)
	}
	cli, err := pair("cli")
	if err != nil {
		return nil, fmt.Errorf("managed Nomad CLI certificate: %w", err)
	}
	if err := verifyNomadCertificate(cli, pool, x509.VerifyOptions{KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		return nil, fmt.Errorf("managed Nomad CLI certificate: %w", err)
	}
	t := &secureNomadTransport{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		MinVersion: tls.VersionTLS12, RootCAs: pool, Certificates: []tls.Certificate{cli},
		VerifyConnection: func(state tls.ConnectionState) error {
			if !state.PeerCertificates[0].Equal(server.Leaf) {
				return errors.New("unexpected managed Nomad server certificate")
			}
			return nil
		},
	}}}
	if s.TokenFile != "" {
		token, err := readNomadSecret(s.TokenFile, 128)
		if err != nil {
			return nil, err
		}
		t.token = strings.TrimSpace(string(token))
		if !nomadUUID.MatchString(t.token) {
			return nil, errors.New("managed Nomad token file must contain one lowercase UUID")
		}
	}
	return &http.Client{Timeout: 2 * time.Second, Transport: t,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}

func verifyNomadCertificate(cert tls.Certificate, pool *x509.CertPool, options x509.VerifyOptions) error {
	options.Roots = pool
	options.Intermediates = x509.NewCertPool()
	for _, raw := range cert.Certificate[1:] {
		intermediate, err := x509.ParseCertificate(raw)
		if err != nil {
			return err
		}
		options.Intermediates.AddCert(intermediate)
	}
	_, err := cert.Leaf.Verify(options)
	return err
}

func readNomadSecret(path string, limit int) ([]byte, error) {
	f, err := textbound.OpenNoFollowRegular(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("managed Nomad secret file %s must be private (mode 0600)", textbound.DisplayPath(path))
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, errors.New("managed Nomad secret file exceeds size limit")
	}
	return data, nil
}
