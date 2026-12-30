package main

// portal_member.go -- the joining side: dial the host and stay connected.
// Outgoing only, so a joined box needs no address others can reach.

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Connection states reported by GET /api/portal.
const (
	portalConnecting   = "connecting"
	portalConnected    = "connected"
	portalReconnecting = "reconnecting"
	portalWrongKey     = "wrong_key" // final: only joining again helps
	portalRefused      = "refused"   // the host says this swe-swe is too old
)

// errPortalWrongKey stops the retry loop: the same key will never work.
var errPortalWrongKey error = portalAnswer{errors.New("the host refused the team key; ask for a new link and join again")}

// errPortalLost is all the user is told when a working link ends; why goes to
// the log.
var errPortalLost = errors.New("the connection was lost")

type portalMemberLink struct {
	portal  *portal
	address string
	key     string
	secret  string // see portal_identity.go
	opts    portalOptions
	cancel  context.CancelFunc

	mu     sync.Mutex
	status string
	err    string
	link   *portalLink // nil unless connected
}

func startPortalMember(p *portal, st portalState) *portalMemberLink {
	ctx, cancel := context.WithCancel(context.Background())
	m := &portalMemberLink{portal: p, address: st.Address, key: st.Key, secret: st.BoxSecret, opts: p.opts, cancel: cancel, status: portalConnecting}
	go func() {
		defer recoverGoroutine("team portal member")
		m.run(ctx)
	}()
	return m
}

func (m *portalMemberLink) stop() { m.cancel() }

func (m *portalMemberLink) set(status string, err error, l *portalLink) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.status, m.link, m.err = status, l, ""
	if err != nil {
		m.err = err.Error()
	}
}

func (m *portalMemberLink) snapshot() (status, errText string, l *portalLink) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status, m.err, m.link
}

func (m *portalMemberLink) run(ctx context.Context) {
	wait := m.opts.retryMin
	for {
		start := time.Now()
		err := m.connectOnce(ctx)
		if ctx.Err() != nil {
			log.Printf("team portal: left %s", m.address)
			return
		}
		if errors.Is(err, errPortalWrongKey) {
			m.set(portalWrongKey, err, nil)
			log.Printf("team portal: %s: %v; not retrying", m.address, err)
			return
		}
		shown := err
		if errors.Is(err, errPortalLost) {
			shown = errPortalLost
		}
		status := portalReconnecting
		if errors.As(err, new(portalRefusal)) {
			status = portalRefused
		}
		m.set(status, shown, nil)
		if time.Since(start) > m.opts.steadyAfter {
			wait = m.opts.retryMin
		}
		log.Printf("team portal: %s: %v; retrying in %s", m.address, err, wait)
		select {
		case <-ctx.Done():
			log.Printf("team portal: left %s", m.address)
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, m.opts.retryMax)
	}
}

// portalDialed is a connection and the challenge that came with it.
type portalDialed struct {
	ws        *websocket.Conn
	challenge string
}

// dial tries the portal's address, then the tunnel port if there is one. The
// first error is the one to show, unless the second came from the portal.
func (m *portalMemberLink) dial(ctx context.Context) (*portalDialed, error) {
	ws, err := m.dialAddress(ctx, m.address)
	if err == nil || ctx.Err() != nil || errors.As(err, new(portalAnswer)) || m.opts.otherAddress == nil {
		return ws, err
	}
	other := m.opts.otherAddress(m.address)
	if other == "" {
		return nil, err
	}
	ws, otherErr := m.dialAddress(ctx, other)
	if otherErr == nil {
		log.Printf("team portal: %s: %v; using %s instead", m.address, err, other)
		return ws, nil
	}
	log.Printf("team portal: %s failed too: %v", other, otherErr)
	if errors.As(otherErr, new(portalAnswer)) {
		return nil, otherErr
	}
	return nil, err
}

func (m *portalMemberLink) dialAddress(ctx context.Context, address string) (*portalDialed, error) {
	offer := &portalCertOffer{load: m.opts.clientCert}
	dialer := websocket.Dialer{
		HandshakeTimeout: portalHandshakeTimeout, Proxy: m.opts.proxy,
		TLSClientConfig: &tls.Config{RootCAs: m.opts.rootCAs, GetClientCertificate: offer.answer},
	}
	hdr := http.Header{"Authorization": {"Bearer " + m.key}}
	wsURL := "ws" + strings.TrimPrefix(address, "http") + portalConnectPath
	ws, resp, err := dialer.DialContext(ctx, wsURL, hdr)
	if err != nil {
		if certErr := offer.explain(resp, err); certErr != nil {
			return nil, certErr
		}
		return nil, explainPortalDialError(resp, err)
	}
	return &portalDialed{ws, resp.Header.Get(portalChallengeHeader)}, nil
}

// connectOnce dials, then serves the link until it ends.
func (m *portalMemberLink) connectOnce(ctx context.Context) error {
	dialed, err := m.dial(ctx)
	if err != nil {
		return err
	}
	conn := newPortalConn(dialed.ws, m.opts.deadAfter)
	defer conn.Close()
	// Leaving closes the connection, wherever it has got to.
	defer context.AfterFunc(ctx, func() { conn.Close() })()

	host, err := conn.handshake(m.portal.currentSelf(), signPortalChallenge(portalIdentity(m.secret, m.key), dialed.challenge))
	if err != nil {
		return explainPortalRefusal(err)
	}
	l := &portalLink{peer: host, since: time.Now()}
	mux := newPortalMux(conn, true, func(s *tunnelStream, target string) { m.portal.handleStream(l, s, target) }, func(ctl tunnelControl) { m.portal.receive(l, ctl) })
	l.mux = mux
	m.set(portalConnected, nil, l)
	log.Printf("team portal: connected to %q at %s (swe-swe %s, protocol %d)", host.Name, m.address, host.Version, host.Protocol)

	done := make(chan struct{})
	defer close(done)
	go func() {
		defer recoverGoroutine("team portal session lists")
		m.portal.sendLists(l, done)
	}()
	go func() {
		defer recoverGoroutine("team portal ping")
		t := time.NewTicker(m.opts.pingEvery)
		defer t.Stop()
		for {
			select {
			case <-done:
				return // the link ended, which run logs
			case <-t.C:
				if err := conn.ping(); err != nil {
					log.Printf("team portal: ping failed, dropping the link: %v", err)
					conn.Close()
					return
				}
			}
		}
	}()
	return fmt.Errorf("%w: %v", errPortalLost, mux.run())
}

// explainPortalDialError turns a failed dial into something a person can act on.
func explainPortalDialError(resp *http.Response, err error) error {
	if resp != nil {
		switch code := resp.StatusCode; {
		case code == http.StatusUnauthorized:
			// Traefik's login check also answers 401 where the host's compose
			// file predates the portal, so only the host's own words count.
			b := make([]byte, 64)
			n, _ := resp.Body.Read(b)
			if strings.TrimSpace(string(b[:n])) == "wrong team key" {
				return errPortalWrongKey
			}
			return errPortalLoginInFront
		case code >= 300 && code < 400:
			return errPortalLoginInFront
		case code == http.StatusNotFound:
			return portalAnswer{errors.New("that machine is not hosting a team portal right now")}
		case code == http.StatusTooManyRequests:
			return portalAnswer{errors.New("the host is refusing connections for a few minutes after too many wrong keys")}
		default:
			return fmt.Errorf("the host answered %s", resp.Status)
		}
	}
	var (
		unknown  x509.UnknownAuthorityError
		hostname x509.HostnameError
		invalid  x509.CertificateInvalidError
		verify   *tls.CertificateVerificationError
	)
	if errors.As(err, &unknown) || errors.As(err, &hostname) || errors.As(err, &invalid) || errors.As(err, &verify) {
		return fmt.Errorf("this machine does not trust the host's certificate: %w", err)
	}
	return fmt.Errorf("cannot reach the host: %w", err)
}

var errPortalLoginInFront = errors.New("the host asks for a login on the portal address; it needs a newer swe-swe, or \"swe-swe init\" and a restart")
