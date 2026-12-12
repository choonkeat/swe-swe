package main

// Chromium on Linux does not read the system CA store
// (update-ca-certificates) for locally-added roots: it only trusts extra
// roots that are in its own NSS database ($HOME/.pki/nssdb). So any SSL
// certificate configured for this environment -- installed by swe-swe init,
// or named by the usual env vars -- is copied into that database before each
// Chromium launch, letting the Agent View browser trust what everything else
// already trusts.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// localCADir is where swe-swe init's Dockerfile (and the dockerless docs)
// install extra certificates for update-ca-certificates.
var localCADir = "/usr/local/share/ca-certificates"

// caEnvVars name cert files the user's environment already points tools at.
// The same three swe-swe init detects on the host.
var caEnvVars = []string{"NODE_EXTRA_CA_CERTS", "NODE_EXTRA_CA_CERTS_BUNDLE", "SSL_CERT_FILE"}

// maxImportCerts guards against importing a whole public root bundle (e.g.
// SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt, ~140 roots): Chromium
// already trusts those.
const maxImportCerts = 20

// runCertutil is indirected so tests need no certutil binary.
var runCertutil = func(args ...string) ([]byte, error) {
	return exec.Command("certutil", args...).CombinedOutput()
}

// nssTrustMu serializes imports: several sessions can start browsers at once
// and they share one NSS database.
var nssTrustMu sync.Mutex

// nssImported remembers what is already in the database this process run, so
// later browser starts skip the certutil calls.
var nssImported = map[string]bool{}

// collectExtraCACerts returns the PEM-encoded root certificates to trust,
// de-duplicated, keyed by a short fingerprint used as the NSS nickname.
func collectExtraCACerts() map[string][]byte {
	var files []string
	_ = filepath.WalkDir(localCADir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".crt") {
			files = append(files, path)
		}
		return nil
	})
	for _, name := range caEnvVars {
		if v := strings.TrimSpace(os.Getenv(name)); v != "" {
			files = append(files, v)
		}
	}

	out := map[string][]byte{}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue // e.g. a host path passed through that does not exist here
		}
		var blocks []*pem.Block
		for rest := data; ; {
			var b *pem.Block
			b, rest = pem.Decode(rest)
			if b == nil {
				break
			}
			if b.Type == "CERTIFICATE" {
				blocks = append(blocks, b)
			}
		}
		if len(blocks) > maxImportCerts {
			continue
		}
		for _, b := range blocks {
			sum := sha256.Sum256(b.Bytes)
			out["swe-swe-"+hex.EncodeToString(sum[:6])] = pem.EncodeToMemory(b)
		}
	}
	return out
}

// syncChromiumTrust imports the extra roots into Chromium's NSS database.
// Best effort: a failure is logged and the browser still starts (pages that
// need the root will show a certificate error, as before).
func syncChromiumTrust() {
	certs := collectExtraCACerts()
	if len(certs) == 0 {
		return
	}
	nssTrustMu.Lock()
	defer nssTrustMu.Unlock()

	pending := 0
	for nick := range certs {
		if !nssImported[nick] {
			pending++
		}
	}
	if pending == 0 {
		return
	}
	if _, err := lookPath("certutil"); err != nil {
		log.Printf("Agent View: %d extra CA certificate(s) found but certutil is missing, so Chromium will not trust them (install libnss3-tools)", pending)
		return
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		log.Printf("Agent View: cannot find HOME for Chromium's NSS database: %v", err)
		return
	}
	dbDir := filepath.Join(home, ".pki", "nssdb")
	db := "sql:" + dbDir
	if _, err := os.Stat(filepath.Join(dbDir, "cert9.db")); err != nil {
		if err := os.MkdirAll(dbDir, 0700); err != nil {
			log.Printf("Agent View: cannot create %s: %v", dbDir, err)
			return
		}
		if out, err := runCertutil("-d", db, "-N", "--empty-password"); err != nil {
			log.Printf("Agent View: certutil -N failed: %v: %s", err, strings.TrimSpace(string(out)))
			return
		}
	}

	tmp, err := os.MkdirTemp("", "swe-swe-ca-")
	if err != nil {
		log.Printf("Agent View: cannot stage CA certificates: %v", err)
		return
	}
	defer os.RemoveAll(tmp)
	for nick, pemBytes := range certs {
		if nssImported[nick] {
			continue
		}
		f := filepath.Join(tmp, nick+".pem")
		if err := os.WriteFile(f, pemBytes, 0600); err != nil {
			log.Printf("Agent View: cannot stage %s: %v", nick, err)
			continue
		}
		// -A with an existing nickname replaces it, so this is idempotent
		// across server restarts.
		if out, err := runCertutil("-d", db, "-A", "-t", "C,,", "-n", nick, "-i", f); err != nil {
			log.Printf("Agent View: certutil -A %s failed: %v: %s", nick, err, strings.TrimSpace(string(out)))
			continue
		}
		nssImported[nick] = true
		log.Printf("Agent View: Chromium now trusts extra CA certificate %s", nick)
	}
}
