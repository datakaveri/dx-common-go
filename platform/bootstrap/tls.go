package bootstrap

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/datakaveri/dx-common-go/platform/config"
)

// serverTLS builds the HTTP listener's TLS configuration from server.tls and
// the Spec's hook, or returns nil for plain HTTP. Every problem is reported
// at boot, naming the file, rather than at the first handshake.
func serverTLS(c config.TLS, hook func(*tls.Config) error) (*tls.Config, error) {
	if !c.Enabled() && hook == nil {
		if c.KeyFile != "" || c.ClientCAFile != "" {
			return nil, errors.New("key_file or client_ca_file is set but cert_file is not")
		}
		return nil, nil
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	switch c.MinVersion {
	case "", "1.2":
	case "1.3":
		cfg.MinVersion = tls.VersionTLS13
	default:
		return nil, fmt.Errorf("min_version %q: use 1.2 or 1.3", c.MinVersion)
	}
	if c.Enabled() {
		if c.KeyFile == "" {
			return nil, errors.New("cert_file is set but key_file is not")
		}
		r, err := newCertReloader(c.CertFile, c.KeyFile)
		if err != nil {
			return nil, err
		}
		cfg.GetCertificate = r.get
	}
	if c.ClientCAFile != "" {
		pem, err := os.ReadFile(c.ClientCAFile)
		if err != nil {
			return nil, fmt.Errorf("client_ca_file: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("client_ca_file %s: no PEM certificates", c.ClientCAFile)
		}
		cfg.ClientCAs = pool
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
	}
	if hook != nil {
		if err := hook(cfg); err != nil {
			return nil, err
		}
	}
	if len(cfg.Certificates) == 0 && cfg.GetCertificate == nil && cfg.GetConfigForClient == nil {
		return nil, errors.New("no server certificate: set server.tls.cert_file and key_file, or supply one in Spec.TLS")
	}
	return cfg, nil
}

// certCheckEvery bounds how often a handshake looks at the files again.
const certCheckEvery = 10 * time.Second

// certReloader serves a key pair from disk and re-reads it when either file
// changes, so a rotated certificate (cert-manager renews well before expiry)
// is picked up without a restart. A failed re-read keeps the last good pair:
// a half-written file during rotation must not take the listener down.
type certReloader struct {
	certFile, keyFile string

	mu        sync.Mutex
	cert      *tls.Certificate
	modTime   time.Time
	checkedAt time.Time
}

func newCertReloader(certFile, keyFile string) (*certReloader, error) {
	r := &certReloader{certFile: certFile, keyFile: keyFile}
	if err := r.load(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *certReloader) load() error {
	cert, err := tls.LoadX509KeyPair(r.certFile, r.keyFile)
	if err != nil {
		return fmt.Errorf("load %s / %s: %w", r.certFile, r.keyFile, err)
	}
	r.cert, r.modTime = &cert, r.lastChange()
	return nil
}

// lastChange is the newer of the two files' modification times.
func (r *certReloader) lastChange() time.Time {
	var t time.Time
	for _, f := range []string{r.certFile, r.keyFile} {
		if st, err := os.Stat(f); err == nil && st.ModTime().After(t) {
			t = st.ModTime()
		}
	}
	return t
}

func (r *certReloader) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if now := time.Now(); now.Sub(r.checkedAt) >= certCheckEvery {
		r.checkedAt = now
		if r.lastChange().After(r.modTime) {
			_ = r.load() // on failure the previous pair stays in r.cert
		}
	}
	return r.cert, nil
}
