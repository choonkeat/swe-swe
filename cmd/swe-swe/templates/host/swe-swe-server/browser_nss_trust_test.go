package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testCAPEM(t *testing.T, cn string) []byte {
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
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestSyncChromiumTrust(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, v := range caEnvVars {
		t.Setenv(v, "")
	}

	extra := testCAPEM(t, "extra test root")
	os.MkdirAll(filepath.Join(dir, "sub"), 0755)
	os.WriteFile(filepath.Join(dir, "sub", "extra.crt"), extra, 0644)
	// The same root again via the env var: imported once.
	envFile := filepath.Join(t.TempDir(), "extra.pem")
	os.WriteFile(envFile, extra, 0644)
	t.Setenv("NODE_EXTRA_CA_CERTS", envFile)
	// A whole public bundle via SSL_CERT_FILE: skipped.
	var bundle []byte
	for i := 0; i < maxImportCerts+1; i++ {
		bundle = append(bundle, testCAPEM(t, "public root")...)
	}
	bundleFile := filepath.Join(t.TempDir(), "bundle.crt")
	os.WriteFile(bundleFile, bundle, 0644)
	t.Setenv("SSL_CERT_FILE", bundleFile)
	// A host path that does not exist in here: skipped quietly.
	t.Setenv("NODE_EXTRA_CA_CERTS_BUNDLE", "/nope/missing.pem")

	origDir, origRun, origLook, origImported := localCADir, runCertutil, lookPath, nssImported
	defer func() { localCADir, runCertutil, lookPath, nssImported = origDir, origRun, origLook, origImported }()
	localCADir = dir
	nssImported = map[string]bool{}
	lookPath = func(string) (string, error) { return "/usr/bin/certutil", nil }
	var calls []string
	runCertutil = func(args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		return nil, nil
	}

	syncChromiumTrust()

	var creates, adds int
	for _, c := range calls {
		if !strings.Contains(c, "sql:"+filepath.Join(home, ".pki", "nssdb")) {
			t.Errorf("certutil not pointed at Chromium's NSS db: %q", c)
		}
		if strings.Contains(c, " -N ") {
			creates++
		}
		if strings.Contains(c, " -A ") {
			adds++
			if !strings.Contains(c, "-t C,,") {
				t.Errorf("root not trusted for TLS servers: %q", c)
			}
		}
	}
	if creates != 1 || adds != 1 {
		t.Fatalf("want 1 db create + 1 import (deduped, bundle skipped), got %d + %d: %v", creates, adds, calls)
	}

	// A second browser start imports nothing new.
	calls = nil
	syncChromiumTrust()
	if len(calls) != 0 {
		t.Errorf("second start re-ran certutil: %v", calls)
	}
}

func TestSyncChromiumTrustNoCerts(t *testing.T) {
	for _, v := range caEnvVars {
		t.Setenv(v, "")
	}
	origDir, origRun := localCADir, runCertutil
	defer func() { localCADir, runCertutil = origDir, origRun }()
	localCADir = t.TempDir()
	runCertutil = func(args ...string) ([]byte, error) {
		t.Errorf("certutil called with no extra certs: %v", args)
		return nil, nil
	}
	syncChromiumTrust()
}
