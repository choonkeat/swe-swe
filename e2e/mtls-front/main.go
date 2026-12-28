// Command mtls-front puts a portal behind mTLS for scripts/e2e-portal.sh, the
// way swe-swe-tunneld does with --mtls-ca.
//
//	mtls-front gen DIR HOST     throwaway CA, server and client certificates
//	mtls-front serve DIR ADDR TARGET
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"
)

func main() {
	switch {
	case len(os.Args) == 4 && os.Args[1] == "gen":
		gen(os.Args[2], os.Args[3])
	case len(os.Args) == 5 && os.Args[1] == "serve":
		serve(os.Args[2], os.Args[3], os.Args[4])
	default:
		log.Fatal("usage: mtls-front gen DIR HOST | serve DIR ADDR TARGET")
	}
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func gen(dir, host string) {
	template := func(serial int64, name string) *x509.Certificate {
		return &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: name},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour)}
	}
	ca := template(1, "e2e CA")
	ca.IsCA, ca.BasicConstraintsValid, ca.KeyUsage = true, true, x509.KeyUsageCertSign
	caPub, caKey, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	write := func(name string, cert *x509.Certificate, pub ed25519.PublicKey, key ed25519.PrivateKey) {
		der, err := x509.CreateCertificate(rand.Reader, cert, ca, pub, caKey)
		must(err)
		pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
		must(err)
		must(os.WriteFile(filepath.Join(dir, name+".crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0644))
		must(os.WriteFile(filepath.Join(dir, name+".key"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}), 0644))
	}
	write("ca", ca, caPub, caKey)
	server := template(2, host)
	server.DNSNames, server.ExtKeyUsage = []string{host}, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	write("server", server, pub, key)
	client := template(3, "owner")
	client.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	pub, key, err = ed25519.GenerateKey(rand.Reader)
	must(err)
	write("client", client, pub, key)
}

func serve(dir, addr, target string) {
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key"))
	must(err)
	caPEM, err := os.ReadFile(filepath.Join(dir, "ca.crt"))
	must(err)
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		log.Fatal("no CA in ca.crt")
	}
	l, err := tls.Listen("tcp", addr, &tls.Config{Certificates: []tls.Certificate{cert}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert})
	must(err)
	log.Printf("mTLS on %s, to %s", addr, target)
	for {
		from, err := l.Accept()
		must(err)
		go func() {
			defer from.Close()
			if err := from.(*tls.Conn).Handshake(); err != nil {
				log.Printf("refused: %v", err)
				return
			}
			to, err := net.Dial("tcp", target)
			if err != nil {
				log.Printf("target: %v", err)
				return
			}
			defer to.Close()
			go func() {
				io.Copy(to, from)
				to.Close()
			}()
			io.Copy(from, to)
		}()
	}
}
