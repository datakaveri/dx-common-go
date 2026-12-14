package bootstrap

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/datakaveri/dx-common-go/platform/config"
)

// pki is a throwaway CA with helpers to issue leaf certificates.
type pki struct {
	t    *testing.T
	dir  string
	ca   *x509.Certificate
	key  *ecdsa.PrivateKey
	pool *x509.CertPool
}

func newPKI(t *testing.T) *pki {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := x509.ParseCertificate(der)
	p := &pki{t: t, dir: t.TempDir(), ca: ca, key: key, pool: x509.NewCertPool()}
	p.pool.AddCert(ca)
	p.write("ca.pem", "CERTIFICATE", der)
	return p
}

func (p *pki) write(name, typ string, der []byte) string {
	f := filepath.Join(p.dir, name)
	if err := os.WriteFile(f, pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}), 0o600); err != nil {
		p.t.Fatal(err)
	}
	return f
}

// issue writes a leaf certificate and key named prefix(.pem|-key.pem).
func (p *pki) issue(prefix, cn string, usage x509.ExtKeyUsage, serial int64) (certFile, keyFile string) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: cn},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{usage}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.ca, &key.PublicKey, p.key)
	if err != nil {
		p.t.Fatal(err)
	}
	kd, _ := x509.MarshalECPrivateKey(key)
	return p.write(prefix+".pem", "CERTIFICATE", der), p.write(prefix+"-key.pem", "EC PRIVATE KEY", kd)
}

// serveTLS runs an http.Server the way bootstrap does: TLSConfig set,
// ServeTLS with no file arguments.
func serveTLS(t *testing.T, cfg *tls.Config) (url string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{TLSConfig: cfg, ReadHeaderTimeout: time.Second, ErrorLog: slog.NewLogLogger(slog.DiscardHandler, slog.LevelError),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			name := "anonymous"
			if r.TLS != nil && len(r.TLS.PeerCertificates) > 0 {
				name = r.TLS.PeerCertificates[0].Subject.CommonName
			}
			_, _ = w.Write([]byte(name))
		})}
	go func() { _ = srv.ServeTLS(ln, "", "") }()
	t.Cleanup(func() { _ = srv.Close() })
	return "https://" + ln.Addr().String()
}

func get(t *testing.T, url string, roots *x509.CertPool, client *tls.Certificate) (string, error) {
	t.Helper()
	tc := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	if client != nil {
		tc.Certificates = []tls.Certificate{*client}
	}
	c := &http.Client{Transport: &http.Transport{TLSClientConfig: tc}, Timeout: 5 * time.Second}
	resp, err := c.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return string(b), err
}

func TestPlainHTTPWhenNothingIsSet(t *testing.T) {
	cfg, err := serverTLS(config.TLS{}, nil)
	if err != nil || cfg != nil {
		t.Fatalf("got %v, %v; want plain HTTP", cfg, err)
	}
}

func TestMisconfigurationFailsAtBoot(t *testing.T) {
	p := newPKI(t)
	cert, key := p.issue("server", "svc", x509.ExtKeyUsageServerAuth, 2)
	for name, c := range map[string]config.TLS{
		"key without cert": {KeyFile: key},
		"cert without key": {CertFile: cert},
		"missing file":     {CertFile: cert, KeyFile: filepath.Join(p.dir, "nope.pem")},
		"bad version":      {CertFile: cert, KeyFile: key, MinVersion: "1.0"},
		"empty CA file":    {CertFile: cert, KeyFile: key, ClientCAFile: key},
	} {
		if _, err := serverTLS(c, nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := serverTLS(config.TLS{}, func(*tls.Config) error { return nil }); err == nil {
		t.Error("a hook that supplies no certificate was accepted")
	}
}

func TestHTTPSAndMutualTLS(t *testing.T) {
	p := newPKI(t)
	cert, key := p.issue("server", "svc", x509.ExtKeyUsageServerAuth, 2)
	ccert, ckey := p.issue("client", "dx-officer-app", x509.ExtKeyUsageClientAuth, 3)
	client, err := tls.LoadX509KeyPair(ccert, ckey)
	if err != nil {
		t.Fatal(err)
	}

	cfg, err := serverTLS(config.TLS{CertFile: cert, KeyFile: key}, nil)
	if err != nil {
		t.Fatal(err)
	}
	url := serveTLS(t, cfg)
	if got, err := get(t, url, p.pool, nil); err != nil || got != "anonymous" {
		t.Fatalf("HTTPS: %q, %v", got, err)
	}

	mcfg, err := serverTLS(config.TLS{CertFile: cert, KeyFile: key, ClientCAFile: filepath.Join(p.dir, "ca.pem"),
		MinVersion: "1.3"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	murl := serveTLS(t, mcfg)
	if _, err := get(t, murl, p.pool, nil); err == nil {
		t.Error("mTLS listener served a client without a certificate")
	}
	if got, err := get(t, murl, p.pool, &client); err != nil || got != "dx-officer-app" {
		t.Errorf("mTLS with a client certificate: %q, %v", got, err)
	}
}

// A rotated certificate is served without a restart.
func TestCertificateReload(t *testing.T) {
	p := newPKI(t)
	cert, key := p.issue("server", "svc", x509.ExtKeyUsageServerAuth, 2)
	r, err := newCertReloader(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	first, _ := r.get(nil)

	// Rotate: a new pair at the same paths, a newer modification time.
	p.issue("server", "svc", x509.ExtKeyUsageServerAuth, 9)
	later := time.Now().Add(time.Minute)
	_ = os.Chtimes(cert, later, later)
	r.mu.Lock()
	r.checkedAt = time.Time{} // skip the 10 s check interval
	r.mu.Unlock()

	second, _ := r.get(nil)
	if first == second {
		t.Fatal("the rotated certificate was not loaded")
	}
	leaf, _ := x509.ParseCertificate(second.Certificate[0])
	if leaf.SerialNumber.Int64() != 9 {
		t.Errorf("serving serial %v, want 9", leaf.SerialNumber)
	}
}
