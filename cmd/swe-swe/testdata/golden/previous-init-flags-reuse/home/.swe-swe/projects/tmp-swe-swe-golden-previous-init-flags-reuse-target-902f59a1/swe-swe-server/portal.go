package main

// portal.go -- the team portal: one swe-swe hosts, the others connect out to
// it, and every box sees the sessions the others share. This file holds the
// role and its API; see portal_host.go and portal_member.go for the two ends
// of a connection, and tasks/2026-12-24-team-portal-shared-sessions.md for the
// design.

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// portalOptions are fixed for a portal's lifetime. Tests shorten the waits.
type portalOptions struct {
	// The member pings, the host answers; silence for deadAfter ends the link.
	pingEvery, deadAfter time.Duration
	// Wait between dials, doubling from retryMin to retryMax. Only a link that
	// lasted steadyAfter resets it, so two boxes sharing one id cannot throw
	// each other out every second.
	retryMin, retryMax, steadyAfter time.Duration
	proxy                           func(*http.Request) (*url.URL, error)
	limiter                         *authRateLimiter
	// For joining a portal behind mTLS: portal_cert.go. nil = no certificate,
	// and no second address to try.
	clientCert   func() (*tls.Certificate, error)
	otherAddress func(address string) string
	rootCAs      *x509.CertPool // nil = the system's
	// How often to look for changes in this box's shared sessions, and how.
	refreshEvery time.Duration
	listOwn      func(*portal) []portalSession
	// The same for recordings, and whether this box has one of its own.
	listRecordings func(*portal) []portalRecording
	hasRecording   func(string) bool
	// findSession looks up a session of this box's own.
	findSession func(string) *Session
	// How long after connecting a missing session may still turn up.
	settleAfter time.Duration
	version     string
}

func defaultPortalOptions() portalOptions {
	return portalOptions{
		pingEvery: 30 * time.Second, deadAfter: 75 * time.Second,
		retryMin: time.Second, retryMax: 30 * time.Second, steadyAfter: 10 * time.Second,
		proxy:   http.ProxyFromEnvironment, // HTTPS_PROXY, HTTP_PROXY, NO_PROXY
		limiter: authLoginLimiter,

		refreshEvery: 2 * time.Second, listOwn: listSharedSessions,
		listRecordings: listSharedRecordings, hasRecording: hasLocalRecording,
		findSession: findLocalSession, settleAfter: 45 * time.Second, version: Version,
	}
}

type portal struct {
	path string
	opts portalOptions

	// changeMu serializes host/join/leave, which save a file and stop links.
	changeMu sync.Mutex

	mu     sync.Mutex
	state  portalState
	links  map[string]*portalLink // host: joined boxes by box id
	member *portalMemberLink      // member: our link to the host
	// host: boxes turned away, by box id. See portal_refuse.go.
	refused map[string]portalRefusedBox
	// host: which box a session or recording belongs to. See portal_claims.go.
	claims      map[string]portalClaim
	names       map[string]portalClaim // the same for names: portal_names.go
	claimsFor   string                 // the portal they were made on
	claimsDirty bool                   // not saved yet
	claimsMu    sync.Mutex             // one save at a time; taken before mu

	// See portal_share.go.
	own       []portalSession // what this box shares
	ownListed bool            // own has been read since the last change
	// Our shared recordings: portal_recordings.go.
	ownRecordings []portalRecording
	wasShared     map[string]bool // ours that left the list; guests may ask why
	changed       chan struct{}   // closed and replaced when any list changes
	refreshCh     chan struct{}
	stopWatch     context.CancelFunc // nil when off
	choicesMu     sync.Mutex         // guards the choices file

	// Serving our sessions to other boxes: portal_owner.go.
	ownerServer *http.Server
	serving     map[string]map[net.Conn]bool // by session

	// Sessions of other boxes opened here: portal_joined.go.
	started   time.Time
	transport *http.Transport
	joinMu    sync.Mutex // one at a time
	joined    map[string]*joinedSession
	gone      map[string]portalSession // were joined, then ended or unshared
}

func newPortal(path string, st portalState, opts portalOptions) *portal {
	p := &portal{path: path, opts: opts, state: st, links: map[string]*portalLink{},
		refused: map[string]portalRefusedBox{}, claims: map[string]portalClaim{}, names: map[string]portalClaim{},
		changed: make(chan struct{}), refreshCh: make(chan struct{}, 1),
		serving: map[string]map[net.Conn]bool{}, started: time.Now(),
		joined: map[string]*joinedSession{}, gone: map[string]portalSession{}, wasShared: map[string]bool{}}
	p.transport = p.newTransport()
	return p
}

// teamPortal is this server's portal. main() replaces it once the home
// directory is known; until then the role is "off".
var teamPortal = newPortal("", portalState{Role: portalOff}, portalOptions{})

// openPortal loads the saved role and, on a joined box, starts connecting.
func openPortal(path string, opts portalOptions) *portal {
	st, err := loadPortalState(path)
	if err != nil {
		log.Printf("team portal: ignoring the saved settings, portal is off: %v", err)
	}
	identifySaved(path, &st)
	p := newPortal(path, st, opts)
	p.ownerServer = p.newOwnerServer() // not in newPortal: teamPortal's initializer cannot refer to it
	p.mu.Lock()
	defer p.mu.Unlock()
	p.startLocked()
	return p
}

// startLocked starts what the current role needs: nothing when off.
func (p *portal) startLocked() {
	if p.state.Role == portalOff {
		return
	}
	if p.state.Role == portalHost {
		p.loadClaimsLocked()
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.stopWatch = cancel
	go func() {
		defer recoverGoroutine("team portal shared sessions")
		p.watchOwn(ctx)
	}()
	if p.state.Role == portalMember {
		p.member = startPortalMember(p, p.state)
	}
}

func (p *portal) self(st portalState) portalPeer {
	return portalPeer{BoxID: st.BoxID, Name: st.nameOrDefault(), Version: p.opts.version, Protocol: portalProtocol}
}

// currentSelf is how this box introduces itself now: it may have been renamed
// since the link was started.
func (p *portal) currentSelf() portalPeer {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.self(p.state)
}

// change saves the new role, then drops the links that belonged to the old one.
func (p *portal) change(name string, edit func(*portalState)) error {
	p.changeMu.Lock()
	defer p.changeMu.Unlock()

	p.mu.Lock()
	st := p.state
	p.mu.Unlock()
	if name = cleanPortalName(name); name != "" {
		st.Name = name
	}
	edit(&st)
	st.identify()
	if err := savePortalState(p.path, st); err != nil {
		return err
	}
	p.saveClaims() // before they may be replaced

	p.mu.Lock()
	oldLinks, oldMember, oldJoined := p.links, p.member, p.joined
	if p.state.Role == portalHost && st.Role == portalHost && p.state.Key == st.Key {
		// Same portal, new name or address: nobody is cut off.
		oldLinks, oldJoined = nil, nil
	} else {
		p.links, p.joined = map[string]*portalLink{}, map[string]*joinedSession{}
		p.refused = map[string]portalRefusedBox{}
	}
	if p.stopWatch != nil {
		p.stopWatch()
	}
	p.state, p.member, p.own, p.ownRecordings, p.ownListed, p.stopWatch = st, nil, nil, nil, false, nil
	p.changedLocked()
	p.startLocked()
	p.nameLinksLocked()
	p.mu.Unlock()

	if oldMember != nil {
		oldMember.stop()
	}
	for _, l := range oldLinks {
		l.mux.close()
	}
	for _, j := range oldJoined {
		releaseJoined(j, "the portal was left or changed")
	}
	return nil
}

var (
	errPortalIsOff  = errors.New("no team portal is set up on this machine")
	errPortalNoName = errors.New("the name is empty")
)

// rename changes this box's name while the portal is on. The new name travels
// with the session list (outgoingLocked), so every link stays up.
func (p *portal) rename(name string) error {
	if name = cleanPortalName(name); name == "" {
		return errPortalNoName
	}
	p.changeMu.Lock()
	defer p.changeMu.Unlock()
	p.mu.Lock()
	st := p.state
	p.mu.Unlock()
	if st.Role == portalOff {
		return errPortalIsOff
	}
	st.Name = name
	if err := savePortalState(p.path, st); err != nil {
		return err
	}
	p.mu.Lock()
	p.state = st
	for i := range p.own {
		p.own[i].Box = name
	}
	p.nameLinksLocked()
	p.changedLocked()
	p.mu.Unlock()
	return nil
}

// host makes this box the meeting point, with the same key as last time.
func (p *portal) host(address, name string) error {
	return p.change(name, func(st *portalState) {
		if st.HostKey == "" {
			st.HostKey = newPortalKey()
		}
		st.Role, st.Address, st.Key = portalHost, address, st.HostKey
	})
}

var errPortalNotHosting = errors.New("this machine is not hosting a team portal")

// regenerate makes a new join link and shuts out everyone holding the old one.
func (p *portal) regenerate() error {
	p.mu.Lock()
	hosting := p.state.Role == portalHost
	p.mu.Unlock()
	if !hosting {
		return errPortalNotHosting
	}
	return p.change("", func(st *portalState) {
		st.HostKey = newPortalKey()
		if st.Role == portalHost {
			st.Key = st.HostKey
		}
	})
}

func (p *portal) join(address, key, name string) error {
	return p.change(name, func(st *portalState) {
		st.Role, st.Address, st.Key = portalMember, address, key
	})
}

// leave turns the portal off, whichever role this box had.
func (p *portal) leave() error {
	p.mu.Lock()
	off := p.state.Role == portalOff
	p.mu.Unlock()
	if off {
		return nil
	}
	return p.change("", func(st *portalState) {
		st.Role, st.Address, st.Key = portalOff, "", ""
	})
}

type portalBoxStatus struct {
	portalPeer
	Since time.Time `json:"since"`
}

type portalStatus struct {
	Role portalRole `json:"role"`
	Name string     `json:"name,omitempty"`
	// DefaultName is what the team sees if no name is typed.
	DefaultName string `json:"default_name,omitempty"`
	// TeamName is what the team sees if another machine has our name already.
	TeamName string `json:"team_name,omitempty"`
	Hostname string `json:"hostname,omitempty"`
	Address  string `json:"address,omitempty"`
	Version  string `json:"version"`
	Protocol int    `json:"protocol"`
	// JoinLink contains the team key. Host only.
	JoinLink string `json:"join_link,omitempty"`
	// Status and Error describe a joined box's link to the host.
	Status string `json:"status,omitempty"`
	Error  string `json:"error,omitempty"`
	// Boxes are the other ends of the live links.
	Boxes []portalBoxStatus `json:"boxes"`
	// Refused are the boxes that must update before they can join. Host only.
	Refused []portalRefusedBox `json:"refused,omitempty"`
	// Sessions are what the other boxes share, and what is still open here.
	Sessions []teamSession `json:"sessions"`
	// Shared are the uuids of this box's own shared sessions.
	Shared []string `json:"shared"`
	// RecordingsTag changes when GET /api/portal/recordings does.
	RecordingsTag string `json:"recordings_tag,omitempty"`
}

func (p *portal) status() portalStatus {
	shared := sharedHere(p.hostname()) // before p.mu: it takes sessionsMu
	p.mu.Lock()
	defer p.mu.Unlock()
	out := portalStatus{
		Role: p.state.Role, Name: p.state.Name, DefaultName: p.state.nameOrDefault(), Address: p.state.Address,
		Hostname: portalHostname(p.state.Address),
		Version:  p.opts.version, Protocol: portalProtocol,
		Boxes: []portalBoxStatus{}, Sessions: p.teamSessionsLocked(), Shared: shared,
		RecordingsTag: p.sharedRecordingsLocked().Tag,
	}
	switch p.state.Role {
	case portalHost:
		out.JoinLink = portalJoinLink(p.state.Address, p.state.Key)
		out.Refused = p.refusedLocked()
		for _, l := range p.links {
			out.Boxes = append(out.Boxes, portalBoxStatus{l.peer, l.since})
		}
		sort.Slice(out.Boxes, func(i, j int) bool {
			a, b := out.Boxes[i], out.Boxes[j]
			return a.Name < b.Name || a.Name == b.Name && a.BoxID < b.BoxID
		})
	case portalMember:
		var l *portalLink
		if out.Status, out.Error, l = p.member.snapshot(); l != nil {
			out.TeamName = p.teamNameLocked(l)
			out.Boxes = append(out.Boxes, portalBoxStatus{l.peer, l.since})
		}
	}
	return out
}

// handleAPI serves the settings, behind the normal login:
//
//	GET  /api/portal                               -> portalStatus
//	GET  /api/portal/recordings                    -> sharedRecordings
//	POST /api/portal/recordings/{uuid}/unshare     -> stop sharing it, whoever's it is
//	POST /api/portal/host  {"address", "name"}     -> portalStatus
//	POST /api/portal/join  {"link", "name"}        -> portalStatus
//	POST /api/portal/name  {"name"}                -> portalStatus, renamed
//	POST /api/portal/leave                         -> portalStatus
//	POST /api/portal/regenerate                    -> portalStatus, new link
func (p *portal) handleAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path == "/api/portal/share" {
		p.handleShareAPI(w, r)
		return
	}
	fail := func(code int, err error) {
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
	}

	action := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/api/portal"), "/")
	wantMethod := http.MethodPost
	if action == "" || action == "recordings" {
		wantMethod = http.MethodGet
	}
	if r.Method != wantMethod {
		fail(http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}

	if rest, ok := strings.CutPrefix(action, "recordings/"); ok {
		if id := recordingToUnshare(rest); id != "" {
			p.handleUnshareRecording(w, r, id)
			return
		}
	}

	var body struct{ Address, Link, Name string }
	if action == "host" || action == "join" || action == "name" {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
			fail(http.StatusBadRequest, errors.New("invalid JSON body"))
			return
		}
	}

	var err error
	switch action {
	case "":
	case "recordings":
		p.mu.Lock()
		list := p.sharedRecordingsLocked()
		p.mu.Unlock()
		json.NewEncoder(w).Encode(list)
		return
	case "host":
		address, perr := parsePortalAddress(body.Address)
		if perr != nil {
			fail(http.StatusBadRequest, perr)
			return
		}
		err = p.host(address, body.Name)
	case "join":
		address, key, perr := parsePortalJoinLink(body.Link)
		if perr != nil {
			fail(http.StatusBadRequest, perr)
			return
		}
		p.mu.Lock()
		own := p.state.HostKey == key
		p.mu.Unlock()
		if own {
			fail(http.StatusBadRequest, errors.New("that is this machine's own link; send it to a teammate"))
			return
		}
		err = p.join(address, key, body.Name)
	case "name":
		err = p.rename(body.Name)
		if errors.Is(err, errPortalNoName) {
			fail(http.StatusBadRequest, err)
			return
		}
		if errors.Is(err, errPortalIsOff) {
			fail(http.StatusConflict, err)
			return
		}
	case "leave":
		err = p.leave()
	case "regenerate":
		if err = p.regenerate(); errors.Is(err, errPortalNotHosting) {
			fail(http.StatusConflict, err)
			return
		}
	default:
		fail(http.StatusNotFound, errors.New("not found"))
		return
	}
	if err != nil {
		log.Printf("team portal: %s failed: %v", action, err)
		fail(http.StatusInternalServerError, errors.New("could not save the portal settings; see the server log"))
		return
	}
	json.NewEncoder(w).Encode(p.status())
}

// route serves the portal's paths and reports whether r was one of them.
func (p *portal) route(w http.ResponseWriter, r *http.Request) bool {
	switch {
	case r.URL.Path == portalConnectPath:
		p.handleConnect(w, r)
	case isPortalAPIPath(r.URL.Path):
		p.handleAPI(w, r)
	default:
		return false
	}
	return true
}

// isPortalAPIPath matches /api/portal and everything below it.
func isPortalAPIPath(path string) bool {
	return path == "/api/portal" || strings.HasPrefix(path, "/api/portal/")
}
