package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type testCA struct {
	cert *x509.Certificate
	key  ed25519.PrivateKey
}

func newTestCA(t *testing.T, name string) testCA {
	t.Helper()
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return testCA{cert, key}
}

func (ca testCA) pool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(ca.cert)
	return p
}

// issue returns a certificate and its key as PEM. No hosts: a client one.
func (ca testCA) issue(t *testing.T, validFor time.Duration, hosts ...string) (certPEM, keyPEM []byte) {
	t.Helper()
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	usage := x509.ExtKeyUsageClientAuth
	if len(hosts) > 0 {
		usage = x509.ExtKeyUsageServerAuth
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "leaf"},
		NotBefore: time.Now().Add(-48 * time.Hour), NotAfter: time.Now().Add(validFor),
		ExtKeyUsage: []x509.ExtKeyUsage{usage}, DNSNames: hosts, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, pub, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, _ := x509.MarshalPKCS8PrivateKey(key)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})
}

func (ca testCA) client(t *testing.T, validFor time.Duration) func() (*tls.Certificate, error) {
	t.Helper()
	cert, err := tls.X509KeyPair(ca.issue(t, validFor))
	if err != nil {
		t.Fatal(err)
	}
	return func() (*tls.Certificate, error) { return &cert, nil }
}

// startTLS serves h over TLS with a certificate for hosts from ca.
func (ca testCA) startTLS(t *testing.T, h http.Handler, cfg *tls.Config, hosts ...string) *httptest.Server {
	t.Helper()
	cert, err := tls.X509KeyPair(ca.issue(t, time.Hour, append(hosts, "localhost")...))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Certificates = []tls.Certificate{cert}
	srv := httptest.NewUnstartedServer(h)
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.TLS = cfg
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

func TestPortalClientCertificate(t *testing.T) {
	serverCA, team, stranger := newTestCA(t, "server"), newTestCA(t, "team"), newTestCA(t, "stranger")
	broken := func() (*tls.Certificate, error) { return nil, errors.New("bad file") }
	const needs = "requires a client certificate, and "
	// want "" = joins. seen = the server got a certificate.
	type outcome struct {
		want string
		seen bool
	}
	ok, okSeen := outcome{}, outcome{seen: true}
	machines := map[string]func() (*tls.Certificate, error){
		"none": nil, "not set up": tunnelClientCertLoader(""), "team's": team.client(t, time.Hour),
		"stranger's": stranger.client(t, time.Hour), "expired": team.client(t, -time.Hour), "broken": broken,
	}
	for _, server := range []struct {
		name string
		auth tls.ClientAuthType
		want map[string]outcome
	}{
		{"no mTLS", tls.NoClientCert, map[string]outcome{
			"none": ok, "not set up": ok, "team's": ok, "stranger's": ok, "expired": ok, "broken": ok}},
		{"optional", tls.VerifyClientCertIfGiven, map[string]outcome{
			"none": ok, "not set up": ok, "team's": okSeen, "stranger's": ok, "expired": {want: needs + "this machine's expired on"}, "broken": ok}},
		{"required", tls.RequireAndVerifyClientCert, map[string]outcome{
			"none": {want: needs + "this machine has none"}, "not set up": {want: needs + "this machine has none"}, "team's": okSeen,
			"stranger's": {want: needs + "does not accept"}, "expired": {want: needs + "this machine's expired on"},
			"broken": {want: needs + "this machine's cannot be used: bad file"}}},
	} {
		for version, max := range map[string]uint16{"TLS 1.2": tls.VersionTLS12, "TLS 1.3": tls.VersionTLS13} {
			for machine, load := range machines {
				t.Run(server.name+"/"+version+"/"+machine, func(t *testing.T) {
					host := newTestPortal(t)
					var seen atomic.Bool
					mux := portalTestMux(host)
					srv := serverCA.startTLS(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						seen.Store(len(r.TLS.PeerCertificates) > 0)
						mux.ServeHTTP(w, r)
					}), &tls.Config{ClientAuth: server.auth, ClientCAs: team.pool(), MaxVersion: max})
					if err := host.host(srv.URL, "Hub"); err != nil {
						t.Fatal(err)
					}
					ann := newTestPortal(t, func(o *portalOptions) { o.clientCert, o.rootCAs = load, serverCA.pool() })
					joinTestPortal(t, ann, host.status().JoinLink, "Ann")
					want := server.want[machine]
					eventually(t, "joined, or: "+want.want, func() bool {
						st := ann.status()
						if want.want == "" {
							return st.Status == portalConnected
						}
						return st.Status == portalReconnecting && strings.Contains(st.Error, want.want)
					})
					if want.want == "" && seen.Load() != want.seen {
						t.Errorf("the portal got a certificate: %v, want %v", seen.Load(), want.seen)
					}
				})
			}
		}
	}
}

// A server that cannot prove who it is must not see our certificate.
func TestPortalCertificateNotShownToUntrustedServer(t *testing.T) {
	team := newTestCA(t, "team")
	for version, max := range map[string]uint16{"TLS 1.2": tls.VersionTLS12, "TLS 1.3": tls.VersionTLS13} {
		t.Run(version, func(t *testing.T) {
			srv := newTestCA(t, "nobody").startTLS(t, http.NotFoundHandler(), &tls.Config{ClientAuth: tls.RequireAnyClientCert, MaxVersion: max})
			var loaded atomic.Bool
			ann := newTestPortal(t, func(o *portalOptions) {
				o.clientCert = func() (*tls.Certificate, error) { loaded.Store(true); return team.client(t, time.Hour)() }
			})
			joinTestPortal(t, ann, portalJoinLink(srv.URL, newPortalKey()), "Ann")
			eventually(t, "distrusts the server", func() bool {
				return strings.Contains(ann.status().Error, "does not trust the host's certificate")
			})
			if loaded.Load() {
				t.Error("offered the certificate")
			}
		})
	}
}

// Behind mTLS the portal's own answers must still get through, and a server
// that refuses in HTTP, as nginx does, is understood too.
func TestPortalHTTPAnswersBehindMTLS(t *testing.T) {
	ca := newTestCA(t, "any")
	for name, tc := range map[string]struct {
		code         int
		body, status string
		want         string
	}{
		"wrong key": {401, "wrong team key\n", portalWrongKey, "refused the team key"},
		"nginx":     {400, "<h1>No required SSL certificate was sent</h1>", portalReconnecting, "this machine has none"},
		"other 403": {403, "go away", portalReconnecting, "the host answered 403"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := ca.startTLS(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.code)
				io.WriteString(w, tc.body)
			}), &tls.Config{ClientAuth: tls.RequestClientCert})
			ann := newTestPortal(t, func(o *portalOptions) { o.rootCAs = ca.pool() })
			joinTestPortal(t, ann, portalJoinLink(srv.URL, newPortalKey()), "Ann")
			eventually(t, tc.want, func() bool {
				st := ann.status()
				return st.Status == tc.status && strings.Contains(st.Error, tc.want)
			})
		})
	}
}

func TestTunnelClientCertLoader(t *testing.T) {
	ca := newTestCA(t, "team")
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("SWE_TUNNEL_KEY", "")
	t.Setenv("SWE_TUNNEL_IDENTITY_KEY", "")
	certPath := filepath.Join(dir, "client.crt")
	load := tunnelClientCertLoader(certPath)
	write := func(path string, b []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := load(); !errors.Is(err, errNoClientCert) {
		t.Errorf("missing file: %v", err)
	}
	cert1, key1 := ca.issue(t, time.Hour)
	write(certPath, cert1)
	if _, err := load(); err == nil || errors.Is(err, errNoClientCert) {
		t.Errorf("missing key: %v", err)
	}
	write(filepath.Join(dir, ".swe-swe-tunnel", "identity.key"), key1)
	if _, err := load(); err != nil {
		t.Errorf("key file: %v", err)
	}
	cert2, key2 := ca.issue(t, time.Hour)
	write(certPath, cert2) // renewed for a key that is in the environment
	if _, err := load(); err == nil {
		t.Error("accepted a key that does not match")
	}
	t.Setenv("SWE_TUNNEL_IDENTITY_KEY", base64.StdEncoding.EncodeToString(key2))
	if _, err := load(); err != nil {
		t.Errorf("key in the environment: %v", err)
	}
	t.Setenv("SWE_TUNNEL_IDENTITY_KEY", "s3cret!")
	if _, err := load(); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("bad key: %v", err)
	}
}

func TestPortalTunnelAddress(t *testing.T) {
	const server, own = "https://tunnel.example.com:9443", "ann-tunnel.example.com"
	for _, tc := range []struct{ address, server, own, want string }{
		{"https://1977.hub-tunnel.example.com", server, own, "https://1977.hub-tunnel.example.com:9443"},
		{"https://1977.hub-tunnel.example.com:8443", server, own, ""},
		{"http://1977.hub-tunnel.example.com", server, own, ""},
		{"https://team.example.org", server, own, ""},
		{"https://badexample.com", server, own, ""},
		{"https://1977.hub-tunnel.example.com", "https://tunnel.example.com", own, ""},
		{"https://1977.hub-tunnel.example.com", "https://tunnel.example.com:443", own, ""},
		{"https://1977.hub-tunnel.example.com", "", own, ""},
		{"https://1977.hub-tunnel.example.com", server, "", ""},
		{"https://team.com", server, "ann.com", ""},
	} {
		if got := portalTunnelAddress(tc.address, tc.server, tc.own); got != tc.want {
			t.Errorf("portalTunnelAddress(%q, %q, %q) = %q, want %q", tc.address, tc.server, tc.own, got, tc.want)
		}
	}
}

// Port 443 goes to something that inspects HTTPS, 9443 to the portal.
func TestPortalTriesTunnelPort(t *testing.T) {
	const name = "1977.hub-tunnel.example.com"
	ca, team, warp := newTestCA(t, "server"), newTestCA(t, "team"), newTestCA(t, "inspector")
	reply := func(code int, body string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
			io.WriteString(w, body)
		})
	}
	for label, tc := range map[string]struct {
		inspector testCA
		on443     http.Handler
		auth443   tls.ClientAuthType
		cert      func() (*tls.Certificate, error)
		badKey    bool
		closed    bool // nothing on 9443
		status    string
		want      string
		tried     bool // 9443
	}{
		"inspector's certificate not trusted": {inspector: warp, on443: reply(502, ""), cert: team.client(t, time.Hour), status: portalConnected, tried: true},
		"inspector answers an error":          {inspector: ca, on443: reply(502, ""), cert: team.client(t, time.Hour), status: portalConnected, tried: true},
		"both fail, the first error is shown": {inspector: ca, on443: reply(502, ""), closed: true, status: portalReconnecting, want: "the host answered 502", tried: true},
		"the portal's own answer wins":        {inspector: ca, on443: reply(502, ""), cert: team.client(t, time.Hour), badKey: true, status: portalWrongKey, want: "refused the team key", tried: true},
		"no certificate, told on 9443":        {inspector: ca, on443: reply(502, ""), status: portalReconnecting, want: "this machine has none", tried: true},
		"clear answer on 443":                 {inspector: ca, on443: reply(401, "wrong team key"), status: portalWrongKey, want: "refused the team key"},
		"certificate needed on 443":           {inspector: ca, on443: reply(200, ""), auth443: tls.RequireAnyClientCert, status: portalReconnecting, want: "this machine has none"},
	} {
		t.Run(label, func(t *testing.T) {
			host := newTestPortal(t)
			real := ca.startTLS(t, portalTestMux(host), &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: team.pool()}, name)
			if err := host.host("https://"+name, "Hub"); err != nil {
				t.Fatal(err)
			}
			front := tc.inspector.startTLS(t, tc.on443, &tls.Config{ClientAuth: tc.auth443}, name)
			var tried atomic.Bool
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				to := front.Listener.Addr().String()
				if r.Host == name+":9443" {
					tried.Store(true)
					if tc.closed {
						http.Error(w, "closed", http.StatusBadGateway)
						return
					}
					to = real.Listener.Addr().String()
				}
				up, err := net.Dial("tcp", to)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadGateway)
					return
				}
				w.WriteHeader(http.StatusOK)
				down, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					up.Close()
					return
				}
				tunnelPipe(up, down)
			}))
			defer proxy.Close()
			proxyURL, _ := url.Parse(proxy.URL)
			ann := newTestPortal(t, func(o *portalOptions) {
				o.proxy, o.rootCAs, o.clientCert = http.ProxyURL(proxyURL), ca.pool(), tc.cert
				o.otherAddress = func(a string) string {
					return portalTunnelAddress(a, "https://tunnel.example.com:9443", "ann-tunnel.example.com")
				}
			})
			link := host.status().JoinLink
			if tc.badKey {
				link = portalJoinLink("https://"+name, newPortalKey())
			}
			joinTestPortal(t, ann, link, "Ann")
			eventually(t, tc.status+" "+tc.want, func() bool {
				st := ann.status()
				return st.Status == tc.status && strings.Contains(st.Error, tc.want)
			})
			if tried.Load() != tc.tried {
				t.Errorf("tried 9443: %v, want %v", tried.Load(), tc.tried)
			}
			if got := ann.status().Address; got != "https://"+name {
				t.Errorf("the shown address changed to %q", got)
			}
		})
	}
}
