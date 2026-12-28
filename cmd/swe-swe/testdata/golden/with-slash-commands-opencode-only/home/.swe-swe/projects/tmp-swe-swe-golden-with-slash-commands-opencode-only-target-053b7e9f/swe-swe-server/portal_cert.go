package main

// portal_cert.go -- joining a portal that sits behind mTLS. The machine shows
// the certificate it already has for its tunnel, and only to a server that
// asks: see tls.Config.GetClientCertificate, which runs after the server's own
// certificate has passed the usual check.

import (
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// errNoClientCert means none is set up, which is fine until a portal needs one.
var errNoClientCert = errors.New("no client certificate is set up")

// tunnelClientCertLoader reads the tunnel's certificate and key anew each time,
// so a renewed one works without a restart.
func tunnelClientCertLoader(certPath string) func() (*tls.Certificate, error) {
	return func() (*tls.Certificate, error) {
		if certPath == "" {
			return nil, errNoClientCert
		}
		certPEM, err := os.ReadFile(certPath)
		if errors.Is(err, os.ErrNotExist) {
			return nil, errNoClientCert
		}
		if err != nil {
			return nil, err
		}
		keyPEM, err := tunnelIdentityKeyPEM()
		if err != nil {
			return nil, err
		}
		cert, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			return nil, err
		}
		return &cert, nil
	}
}

// tunnelIdentityKeyPEM finds the key where the swe-swe-tunnel client does: the
// one typed in Settings, then the environment, then the file.
func tunnelIdentityKeyPEM() ([]byte, error) {
	inline := liveTunnelRuntime.currentIdentityKey()
	if inline == "" {
		inline = os.Getenv("SWE_TUNNEL_IDENTITY_KEY")
	}
	if inline != "" {
		key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(inline))
		if err != nil {
			return nil, errors.New("the tunnel identity key is not valid base64")
		}
		return key, nil
	}
	path := os.Getenv("SWE_TUNNEL_KEY")
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		path = filepath.Join(home, ".swe-swe-tunnel", "identity.key")
	}
	return os.ReadFile(path)
}

// portalCertOffer is what happened to the client certificate in one dial.
type portalCertOffer struct {
	load  func() (*tls.Certificate, error) // nil: none
	asked bool
	sent  bool
	cert  *tls.Certificate
	err   error // why there is no usable certificate
}

// answer implements tls.Config.GetClientCertificate. It never fails: an empty
// certificate means "none", and the server decides whether that will do.
func (o *portalCertOffer) answer(req *tls.CertificateRequestInfo) (*tls.Certificate, error) {
	o.asked, o.err = true, errNoClientCert
	if o.load != nil {
		o.cert, o.err = o.load()
	}
	if o.err != nil || req.SupportsCertificate(o.cert) != nil {
		return &tls.Certificate{}, nil
	}
	o.sent = true
	return o.cert, nil
}

// explain says what is wrong with the client certificate, or returns nil when
// the dial failed for another reason.
func (o *portalCertOffer) explain(resp *http.Response, err error) error {
	if !o.asked {
		return nil
	}
	var op *net.OpError
	alert := errors.As(err, &op) && op.Op == "remote error"
	// The server may hang up before its reason gets here.
	cut := errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
	switch {
	case resp != nil:
		// Some servers finish the handshake and then refuse in HTTP.
		if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusForbidden {
			return nil // and leave the body for explainPortalDialError
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		if !strings.Contains(strings.ToLower(string(b)), "certificate") {
			return nil
		}
	case alert:
	case cut && !o.sent:
	default:
		return nil
	}

	const needs = "this portal requires a client certificate, and "
	switch {
	case errors.Is(o.err, errNoClientCert):
		return portalAnswer{errors.New(needs + "this machine has none")}
	case o.err != nil:
		return portalAnswer{fmt.Errorf(needs+"this machine's cannot be used: %w", o.err)}
	case o.cert.Leaf != nil && time.Now().After(o.cert.Leaf.NotAfter):
		return portalAnswer{fmt.Errorf(needs+"this machine's expired on %s", o.cert.Leaf.NotAfter.Format("2006-01-02"))}
	case !o.sent:
		return portalAnswer{errors.New(needs + "does not accept the kind this machine has")}
	case resp != nil:
		return portalAnswer{errors.New("the portal did not accept this machine's client certificate")}
	}
	return portalAnswer{fmt.Errorf("the portal did not accept this machine's client certificate: %w", err)}
}

// portalAnswer is an error that comes from the portal itself, so another way
// to reach it would not help.
type portalAnswer struct{ error }

func (e portalAnswer) Unwrap() error { return e.error }

// portalTunnelAddress is a second way to a portal on this machine's own tunnel
// server: the port this machine's tunnel uses. A network that inspects HTTPS
// on 443 strips client certificates, and may leave that port alone. Returns ""
// when there is none to try.
func portalTunnelAddress(address, tunnelServerURL, ownHostname string) string {
	portal, err := url.Parse(address)
	if err != nil || portal.Scheme != "https" || portal.Port() != "" {
		return ""
	}
	server, err := url.Parse(tunnelServerURL)
	if err != nil || server.Scheme != "https" || server.Port() == "" || server.Port() == "443" {
		return ""
	}
	// Tunnel hostnames are one label below the server's domain.
	_, domain, _ := strings.Cut(strings.ToLower(ownHostname), ".")
	if !strings.Contains(domain, ".") || !strings.HasSuffix(portal.Hostname(), "."+domain) {
		return ""
	}
	return "https://" + net.JoinHostPort(portal.Hostname(), server.Port())
}

func liveTunnelAddress(address string) string {
	return portalTunnelAddress(address, liveTunnelRuntime.snapshot().ServerURL, getLiveTunnelHostname())
}
