package core

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sync"
)

// TLSConfig configures trust in the VMS server certificate and the client
// certificate presented when VMS requires mTLS. Each item is given either as a
// file path or as PEM material, not both.
type TLSConfig struct {
	// CACertPath / CACertPEM is the CA bundle that signs the VMS server certificate
	// (custom certificate installed via PATCH /vms/{id}/set_certificate/). When set,
	// it replaces the system roots. Read once when the session is created.
	// Ignored when VMSConfig.SslVerify is set to false.
	CACertPath string
	CACertPEM  []byte

	// ClientCertPath + ClientKeyPath / ClientCertPEM + ClientKeyPEM is the client
	// certificate and private key presented to VMS when it verifies clients
	// (PATCH /vms/{id}/set_client_certificate/). VMS rejects any connection without
	// it, including JWT login. Files are re-read on each new TLS connection, so a
	// rotated pair is used without recreating the session.
	ClientCertPath string
	ClientKeyPath  string
	ClientCertPEM  []byte
	ClientKeyPEM   []byte

	// ServerName overrides the host name used for SNI and server certificate
	// verification, e.g. when Host is an IP that is not in the certificate SAN.
	ServerName string
}

func (t *TLSConfig) validate() error {
	if t.CACertPath != "" && len(t.CACertPEM) > 0 {
		return errors.New("tls: set either CACertPath or CACertPEM, not both")
	}
	hasClientPath := t.ClientCertPath != "" || t.ClientKeyPath != ""
	hasClientPEM := len(t.ClientCertPEM) > 0 || len(t.ClientKeyPEM) > 0
	if hasClientPath && hasClientPEM {
		return errors.New("tls: set either ClientCertPath/ClientKeyPath or ClientCertPEM/ClientKeyPEM, not both")
	}
	if hasClientPath && (t.ClientCertPath == "" || t.ClientKeyPath == "") {
		return errors.New("tls: ClientCertPath and ClientKeyPath must be set together")
	}
	if hasClientPEM && (len(t.ClientCertPEM) == 0 || len(t.ClientKeyPEM) == 0) {
		return errors.New("tls: ClientCertPEM and ClientKeyPEM must be set together")
	}
	return nil
}

func (t *TLSConfig) rootCAs() (*x509.CertPool, error) {
	caPEM := t.CACertPEM
	if t.CACertPath != "" {
		data, err := os.ReadFile(t.CACertPath)
		if err != nil {
			return nil, fmt.Errorf("tls: read CA bundle: %w", err)
		}
		caPEM = data
	}
	if len(caPEM) == 0 {
		return nil, nil
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("tls: no PEM certificates found in CA bundle")
	}
	return pool, nil
}

// vmsTLS is a built *tls.Config plus an identity of the VMSConfig settings it was
// built from. *tls.Config itself is not comparable (cert pools, callbacks), so
// equal compares the identity instead.
type vmsTLS struct {
	config *tls.Config
	// key is equal for equivalent settings and empty when TLSOpts is set:
	// functions cannot be compared, so such settings equal nothing.
	key string
}

const noTLSSettingsKey = "none"

// newVMSTLS builds the TLS settings for API requests and JWT login/refresh.
func newVMSTLS(config *VMSConfig) (*vmsTLS, error) {
	tlsConfig, err := buildTLSConfig(config)
	if err != nil {
		return nil, err
	}
	return &vmsTLS{config: tlsConfig, key: tlsSettingsKey(config)}, nil
}

// clone returns a copy for one transport (net/http may modify NextProtos in place).
// Nil means no settings were built.
func (t *vmsTLS) clone() *tls.Config {
	if t == nil {
		return nil
	}
	return t.config.Clone()
}

// equal treats nil as settings built without TLS and TLSOpts.
func (t *vmsTLS) equal(other *vmsTLS) bool {
	key := t.identity()
	return key != "" && key == other.identity()
}

func (t *vmsTLS) identity() string {
	if t == nil {
		return noTLSSettingsKey
	}
	return t.key
}

func buildTLSConfig(config *VMSConfig) (*tls.Config, error) {
	tlsConfig := &tls.Config{
		// Verification is on unless the caller explicitly sets SslVerify to false.
		InsecureSkipVerify: !config.SslVerifyEnabled(), // #nosec G402 -- explicit opt-out: SslVerify points to false. nosemgrep: go.lang.security.audit.crypto.insecure-skip-verify
		MinVersion:         tls.VersionTLS12,
	}
	if t := config.TLS; t != nil {
		if err := t.validate(); err != nil {
			return nil, err
		}
		tlsConfig.ServerName = t.ServerName
		if config.SslVerifyEnabled() {
			pool, err := t.rootCAs()
			if err != nil {
				return nil, err
			}
			tlsConfig.RootCAs = pool
		}
		switch {
		case t.ClientCertPath != "":
			reloader := sharedClientCertReloader(t.ClientCertPath, t.ClientKeyPath)
			if _, err := reloader.GetClientCertificate(nil); err != nil {
				return nil, err
			}
			tlsConfig.GetClientCertificate = reloader.GetClientCertificate
		case len(t.ClientCertPEM) > 0:
			cert, err := tls.X509KeyPair(t.ClientCertPEM, t.ClientKeyPEM)
			if err != nil {
				return nil, fmt.Errorf("tls: load client key pair: %w", err)
			}
			tlsConfig.Certificates = []tls.Certificate{cert}
		}
	}
	for _, opt := range config.TLSOpts {
		if opt != nil {
			opt(tlsConfig)
		}
	}
	return tlsConfig, nil
}

func tlsSettingsKey(config *VMSConfig) string {
	if len(config.TLSOpts) > 0 {
		return ""
	}
	t := config.TLS
	if t == nil {
		return noTLSSettingsKey
	}
	h := sha256.New()
	for _, part := range [][]byte{
		[]byte(t.CACertPath), t.CACertPEM,
		[]byte(t.ClientCertPath), []byte(t.ClientKeyPath),
		t.ClientCertPEM, t.ClientKeyPEM,
		[]byte(t.ServerName),
	} {
		_, _ = fmt.Fprintf(h, "%d:", len(part))
		_, _ = h.Write(part)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// clientCertReloaders holds one reloader per cert/key path pair, so API requests and
// JWT login of every session using the same files always present the same pair.
var clientCertReloaders sync.Map

func sharedClientCertReloader(certPath, keyPath string) *clientCertReloader {
	reloader, _ := clientCertReloaders.LoadOrStore(
		certPath+"\x00"+keyPath,
		&clientCertReloader{certPath: certPath, keyPath: keyPath},
	)
	return reloader.(*clientCertReloader)
}

// clientCertReloader serves a client key pair from files and reloads it when
// their content changes.
type clientCertReloader struct {
	certPath, keyPath string

	mu      sync.Mutex
	certPEM []byte
	keyPEM  []byte
	cert    *tls.Certificate
}

func (r *clientCertReloader) GetClientCertificate(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	certPEM, certErr := os.ReadFile(r.certPath)
	keyPEM, keyErr := os.ReadFile(r.keyPath)
	if err := errors.Join(certErr, keyErr); err != nil {
		if r.cert != nil {
			return r.cert, nil
		}
		return nil, fmt.Errorf("tls: read client key pair: %w", err)
	}
	if r.cert != nil && bytes.Equal(certPEM, r.certPEM) && bytes.Equal(keyPEM, r.keyPEM) {
		return r.cert, nil
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		// Keep the last good pair while a rotation has written only one of the files.
		if r.cert != nil {
			return r.cert, nil
		}
		return nil, fmt.Errorf("tls: load client key pair: %w", err)
	}
	r.certPEM, r.keyPEM, r.cert = certPEM, keyPEM, &cert
	return r.cert, nil
}
