package core

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Targets for VMSConfig.SslVerify in tests; never modified.
var (
	sslVerifyOn  = true
	sslVerifyOff = false
)

type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

func newTestCA(t *testing.T, cn string) *testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &testCA{cert: cert, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

func (ca *testCA) issue(t *testing.T, cn string, server bool) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	if server {
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		tmpl.IPAddresses = []net.IP{net.ParseIP("127.0.0.1"), net.IPv6loopback}
		tmpl.DNSNames = []string{"localhost"}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
}

// peerLog records the client certificate CN seen per request path.
type peerLog struct {
	mu   sync.Mutex
	seen map[string]string
}

func (p *peerLog) get(path string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	cn, ok := p.seen[path]
	return cn, ok
}

func (p *peerLog) apiCN() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	for path, cn := range p.seen {
		if path != "/api/token/" {
			return cn
		}
	}
	return ""
}

// newVMSTLSServer starts a fake VMS. With clientCA set it requires a client
// certificate signed by it, like VMS after set_client_certificate.
func newVMSTLSServer(t *testing.T, serverCA, clientCA *testCA) (*httptest.Server, *peerLog) {
	t.Helper()
	peers := &peerLog{seen: map[string]string{}}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cn := ""
		if len(r.TLS.PeerCertificates) > 0 {
			cn = r.TLS.PeerCertificates[0].Subject.CommonName
		}
		peers.mu.Lock()
		peers.seen[r.URL.Path] = cn
		peers.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/token/" {
			_ = json.NewEncoder(w).Encode(map[string]string{"access": "access", "refresh": "refresh"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 1})
	}))
	certPEM, keyPEM := serverCA.issue(t, "vms", true)
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	if clientCA != nil {
		pool := x509.NewCertPool()
		pool.AddCert(clientCA.cert)
		server.TLS.ClientCAs = pool
		server.TLS.ClientAuth = tls.RequireAndVerifyClientCert
	}
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	t.Cleanup(server.Close)
	return server, peers
}

func isolateAuthenticators(t *testing.T) {
	t.Helper()
	authenticatorsMu.Lock()
	original := authenticators
	authenticators = nil
	authenticatorsMu.Unlock()
	t.Cleanup(func() {
		authenticatorsMu.Lock()
		authenticators = original
		authenticatorsMu.Unlock()
	})
}

func tlsSessionConfig(server *httptest.Server, tlsConfig *TLSConfig) *VMSConfig {
	host, port := parseTestServerAddress(server.Listener.Addr().String())
	timeout := 10 * time.Second
	return &VMSConfig{
		Host:       host,
		Port:       port,
		Username:   "admin",
		Password:   "secret",
		SslVerify:  &sslVerifyOn,
		TLS:        tlsConfig,
		Timeout:    &timeout,
		ApiVersion: "latest",
		UserAgent:  "test",
	}
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestVMSSession_MTLSWithPEM(t *testing.T) {
	isolateAuthenticators(t)
	serverCA, clientCA := newTestCA(t, "server-ca"), newTestCA(t, "client-ca")
	server, peers := newVMSTLSServer(t, serverCA, clientCA)
	certPEM, keyPEM := clientCA.issue(t, "client-a", false)

	session, err := NewVMSSession(tlsSessionConfig(server, &TLSConfig{
		CACertPEM:     serverCA.pem,
		ClientCertPEM: certPEM,
		ClientKeyPEM:  keyPEM,
	}))
	if err != nil {
		t.Fatalf("NewVMSSession: %v", err)
	}
	if _, err := session.Get(context.Background(), "views", nil, nil); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if cn, ok := peers.get("/api/token/"); !ok || cn != "client-a" {
		t.Errorf("JWT login client cert CN = %q (seen=%v), want client-a", cn, ok)
	}
	if cn := peers.apiCN(); cn != "client-a" {
		t.Errorf("API request client cert CN = %q, want client-a", cn)
	}
}

func TestVMSSession_MTLSWithoutClientCertFails(t *testing.T) {
	isolateAuthenticators(t)
	serverCA, clientCA := newTestCA(t, "server-ca"), newTestCA(t, "client-ca")
	server, _ := newVMSTLSServer(t, serverCA, clientCA)

	session, err := NewVMSSession(tlsSessionConfig(server, &TLSConfig{CACertPEM: serverCA.pem}))
	if err != nil {
		t.Fatalf("NewVMSSession: %v", err)
	}
	if _, err := session.Get(context.Background(), "views", nil, nil); err == nil {
		t.Fatal("expected handshake failure without a client certificate")
	}
}

func TestVMSSession_CustomCA(t *testing.T) {
	isolateAuthenticators(t)
	serverCA := newTestCA(t, "server-ca")
	server, _ := newVMSTLSServer(t, serverCA, nil)
	caPath := filepath.Join(t.TempDir(), "ca.crt")
	writeFile(t, caPath, serverCA.pem)

	tests := []struct {
		name    string
		tls     *TLSConfig
		wantErr bool
	}{
		{name: "system roots reject private CA", tls: nil, wantErr: true},
		{name: "CA from path", tls: &TLSConfig{CACertPath: caPath}},
		{name: "CA from PEM", tls: &TLSConfig{CACertPEM: serverCA.pem}},
		{name: "wrong CA", tls: &TLSConfig{CACertPEM: newTestCA(t, "other-ca").pem}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			session, err := NewVMSSession(tlsSessionConfig(server, tt.tls))
			if err != nil {
				t.Fatalf("NewVMSSession: %v", err)
			}
			_, err = session.Get(context.Background(), "views", nil, nil)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Get error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestVMSSession_ClientCertFilesRotation(t *testing.T) {
	isolateAuthenticators(t)
	serverCA, clientCA := newTestCA(t, "server-ca"), newTestCA(t, "client-ca")
	server, peers := newVMSTLSServer(t, serverCA, clientCA)
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	certPEM, keyPEM := clientCA.issue(t, "client-a", false)
	writeFile(t, certPath, certPEM)
	writeFile(t, keyPath, keyPEM)

	session, err := NewVMSSession(tlsSessionConfig(server, &TLSConfig{
		CACertPEM:      serverCA.pem,
		ClientCertPath: certPath,
		ClientKeyPath:  keyPath,
	}))
	if err != nil {
		t.Fatalf("NewVMSSession: %v", err)
	}
	if _, err := session.Get(context.Background(), "views", nil, nil); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if cn := peers.apiCN(); cn != "client-a" {
		t.Fatalf("client cert CN = %q, want client-a", cn)
	}

	certPEM, keyPEM = clientCA.issue(t, "client-b", false)
	writeFile(t, certPath, certPEM)
	writeFile(t, keyPath, keyPEM)
	session.HTTPClient().CloseIdleConnections()

	if _, err := session.Get(context.Background(), "views", nil, nil); err != nil {
		t.Fatalf("Get after rotation: %v", err)
	}
	if cn := peers.apiCN(); cn != "client-b" {
		t.Fatalf("client cert CN after rotation = %q, want client-b", cn)
	}
}

func TestClientCertReloader_KeepsLastGoodPair(t *testing.T) {
	ca := newTestCA(t, "client-ca")
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	certA, keyA := ca.issue(t, "client-a", false)
	certB, keyB := ca.issue(t, "client-b", false)
	writeFile(t, certPath, certA)
	writeFile(t, keyPath, keyA)
	r := &clientCertReloader{certPath: certPath, keyPath: keyPath}

	assertCN := func(want string) {
		t.Helper()
		cert, err := r.GetClientCertificate(nil)
		if err != nil {
			t.Fatalf("GetClientCertificate: %v", err)
		}
		leaf, err := x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		if leaf.Subject.CommonName != want {
			t.Fatalf("CN = %q, want %q", leaf.Subject.CommonName, want)
		}
	}

	assertCN("client-a")
	writeFile(t, certPath, certB) // key not rotated yet: mismatched pair
	assertCN("client-a")
	writeFile(t, keyPath, keyB)
	assertCN("client-b")
	if err := os.Remove(certPath); err != nil {
		t.Fatal(err)
	}
	assertCN("client-b")
}

func TestSslVerifyDefaultsToTrue(t *testing.T) {
	tests := []struct {
		name      string
		sslVerify *bool
		want      bool
	}{
		{name: "unset verifies", sslVerify: nil, want: true},
		{name: "true verifies", sslVerify: &sslVerifyOn, want: true},
		{name: "false skips verification", sslVerify: &sslVerifyOff, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := &VMSConfig{SslVerify: tt.sslVerify}
			if got := config.SslVerifyEnabled(); got != tt.want {
				t.Fatalf("SslVerifyEnabled() = %v, want %v", got, tt.want)
			}
			built, err := buildTLSConfig(config)
			if err != nil {
				t.Fatal(err)
			}
			if built.InsecureSkipVerify == tt.want {
				t.Fatalf("InsecureSkipVerify = %v, want %v", built.InsecureSkipVerify, !tt.want)
			}
		})
	}
}

func TestVMSSession_DefaultRejectsUnverifiedServer(t *testing.T) {
	isolateAuthenticators(t)
	server, _ := newVMSTLSServer(t, newTestCA(t, "server-ca"), nil)
	config := tlsSessionConfig(server, nil)
	config.SslVerify = nil

	session, err := NewVMSSession(config)
	if err != nil {
		t.Fatalf("NewVMSSession: %v", err)
	}
	if _, err := session.Get(context.Background(), "views", nil, nil); err == nil {
		t.Fatal("expected certificate verification failure with default SslVerify")
	}
}

func TestSharedClientCertReloader(t *testing.T) {
	dir := t.TempDir()
	certA, keyA := filepath.Join(dir, "a.crt"), filepath.Join(dir, "a.key")
	certB := filepath.Join(dir, "b.crt")

	if sharedClientCertReloader(certA, keyA) != sharedClientCertReloader(certA, keyA) {
		t.Error("same cert/key paths must share one reloader")
	}
	if sharedClientCertReloader(certA, keyA) == sharedClientCertReloader(certB, keyA) {
		t.Error("different cert paths must not share a reloader")
	}
}

func TestNewTLSConfig(t *testing.T) {
	ca := newTestCA(t, "ca")
	certPEM, keyPEM := ca.issue(t, "client", false)
	missing := filepath.Join(t.TempDir(), "missing.pem")

	errTests := []struct {
		name string
		tls  *TLSConfig
		want string
	}{
		{name: "CA path and PEM", tls: &TLSConfig{CACertPath: "ca.crt", CACertPEM: ca.pem}, want: "CACertPath or CACertPEM"},
		{name: "client path and PEM", tls: &TLSConfig{ClientCertPath: "c", ClientKeyPath: "k", ClientCertPEM: certPEM}, want: "not both"},
		{name: "client cert path without key", tls: &TLSConfig{ClientCertPath: "c"}, want: "set together"},
		{name: "client key PEM without cert", tls: &TLSConfig{ClientKeyPEM: keyPEM}, want: "set together"},
		{name: "invalid CA PEM", tls: &TLSConfig{CACertPEM: []byte("not a cert")}, want: "no PEM certificates"},
		{name: "missing CA file", tls: &TLSConfig{CACertPath: missing}, want: "read CA bundle"},
		{name: "mismatched client pair", tls: &TLSConfig{ClientCertPEM: certPEM, ClientKeyPEM: []byte("bad")}, want: "client key pair"},
		{name: "missing client files", tls: &TLSConfig{ClientCertPath: missing, ClientKeyPath: missing}, want: "client key pair"},
	}
	for _, tt := range errTests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := buildTLSConfig(&VMSConfig{SslVerify: &sslVerifyOn, TLS: tt.tls})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want containing %q", err, tt.want)
			}
		})
	}

	t.Run("CA ignored when SslVerify is false", func(t *testing.T) {
		got, err := buildTLSConfig(&VMSConfig{SslVerify: &sslVerifyOff, TLS: &TLSConfig{
			CACertPEM: ca.pem, ClientCertPEM: certPEM, ClientKeyPEM: keyPEM,
		}})
		if err != nil {
			t.Fatal(err)
		}
		if !got.InsecureSkipVerify || got.RootCAs != nil {
			t.Fatalf("InsecureSkipVerify=%v RootCAs=%v, want true/nil", got.InsecureSkipVerify, got.RootCAs)
		}
		if len(got.Certificates) != 1 {
			t.Fatalf("client certificates = %d, want 1", len(got.Certificates))
		}
	})

	t.Run("TLSOpts applied last", func(t *testing.T) {
		got, err := buildTLSConfig(&VMSConfig{
			SslVerify: &sslVerifyOn,
			TLS:       &TLSConfig{ServerName: "from-tls"},
			TLSOpts: []func(*tls.Config){
				nil,
				func(c *tls.Config) { c.MinVersion = tls.VersionTLS13 },
				func(c *tls.Config) { c.ServerName = "from-opts" },
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if got.MinVersion != tls.VersionTLS13 || got.ServerName != "from-opts" || got.InsecureSkipVerify {
			t.Fatalf("got MinVersion=%x ServerName=%q InsecureSkipVerify=%v", got.MinVersion, got.ServerName, got.InsecureSkipVerify)
		}
	})
}

func TestVMSTLSEqual(t *testing.T) {
	ca := newTestCA(t, "ca")
	build := func(config *VMSConfig) *vmsTLS {
		t.Helper()
		settings, err := newVMSTLS(config)
		if err != nil {
			t.Fatal(err)
		}
		return settings
	}
	plain := build(&VMSConfig{})
	withCA := build(&VMSConfig{SslVerify: &sslVerifyOn, TLS: &TLSConfig{CACertPEM: ca.pem}})
	withOpts := build(&VMSConfig{TLSOpts: []func(*tls.Config){func(*tls.Config) {}}})

	tests := []struct {
		name string
		a, b *vmsTLS
		want bool
	}{
		{name: "nil equals settings without TLS", a: nil, b: plain, want: true},
		{name: "same settings, separate builds", a: withCA, b: build(&VMSConfig{SslVerify: &sslVerifyOn, TLS: &TLSConfig{CACertPEM: ca.pem}}), want: true},
		{name: "custom CA vs none", a: withCA, b: plain, want: false},
		{name: "TLSOpts never equal, not even itself", a: withOpts, b: withOpts, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.a.equal(tt.b); got != tt.want {
				t.Fatalf("equal = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCreateAuthenticator_SharedOnlyWithSameTLS(t *testing.T) {
	isolateAuthenticators(t)
	caA, caB := newTestCA(t, "ca-a"), newTestCA(t, "ca-b")
	create := func(tlsConfig *TLSConfig, opts ...func(*tls.Config)) Authenticator {
		t.Helper()
		auth, err := createAuthenticator(&VMSConfig{
			Host: "vms.example.com", Port: 443, Username: "admin", Password: "secret",
			SslVerify: &sslVerifyOn, TLS: tlsConfig, TLSOpts: opts,
		})
		if err != nil {
			t.Fatal(err)
		}
		return auth
	}

	plain := create(nil)
	if create(nil) != plain {
		t.Error("configs without TLS settings should share an authenticator")
	}
	withA := create(&TLSConfig{CACertPEM: caA.pem})
	if withA == plain {
		t.Error("custom CA must not share the default authenticator")
	}
	if create(&TLSConfig{CACertPEM: caA.pem}) != withA {
		t.Error("identical TLS settings should share an authenticator")
	}
	if create(&TLSConfig{CACertPEM: caB.pem}) == withA {
		t.Error("different CAs must not share an authenticator")
	}
	opt := func(c *tls.Config) {}
	if create(nil, opt) == create(nil, opt) {
		t.Error("configs with TLSOpts must never share an authenticator")
	}
}
