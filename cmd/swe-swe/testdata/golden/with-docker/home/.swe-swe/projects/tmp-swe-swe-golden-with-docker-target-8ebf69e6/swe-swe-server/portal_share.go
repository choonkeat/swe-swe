package main

// portal_share.go -- which of this box's sessions are shared on the portal, and
// the list of everyone's.
//
// Lists always travel whole: a joined box sends the host all it shares, the
// host sends every box the merged list. Nothing is incremental, so a reconnect
// cannot leave leftovers, and a lost link simply drops that box's list.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// portalSession is one shared session as other boxes see it.
type portalSession struct {
	UUID      string `json:"uuid"`
	Name      string `json:"name"`
	Assistant string `json:"assistant"`
	Mode      string `json:"mode"`
	Repo      string `json:"repo"` // "owner/repo@branch", or the folder name
	Busy      *bool  `json:"busy,omitempty"`
	// Preview: its app is running. Boxes older than this field never say so.
	Preview bool `json:"preview,omitempty"`
	// BoxID and Box say whose it is. The host fills them in from the link the
	// list came over, so a box can only speak for itself.
	BoxID string `json:"box_id"`
	Box   string `json:"box"`
	// What that box runs, for a warning on the page. Filled in likewise.
	Version  string `json:"version,omitempty"`
	Protocol int    `json:"protocol,omitempty"`
}

// ownedBy marks s as a session of the box peer.
func (s *portalSession) ownedBy(peer portalPeer) {
	s.BoxID, s.Box, s.Version, s.Protocol = peer.BoxID, peer.Name, peer.Version, peer.Protocol
}

// portalMaxShared bounds what one box may list.
const portalMaxShared = 200

// cleanPortalSessions makes a list from another box safe to keep.
func cleanPortalSessions(in []portalSession) []portalSession {
	seen := map[string]bool{}
	out := []portalSession{}
	for _, s := range in {
		if _, err := uuid.Parse(s.UUID); err != nil || seen[s.UUID] {
			continue
		}
		seen[s.UUID] = true
		s.Name, s.Assistant, s.Mode = cleanPortalName(s.Name), cleanPortalName(s.Assistant), cleanPortalName(s.Mode)
		s.Repo, s.Box, s.BoxID, s.Version = cleanPortalName(s.Repo), cleanPortalName(s.Box), cleanPortalName(s.BoxID), cleanPortalName(s.Version)
		out = append(out, s)
	}
	return out
}

// changedLocked wakes every link's sender. Call with p.mu held.
func (p *portal) changedLocked() {
	close(p.changed)
	p.changed = make(chan struct{})
}

// refreshSoon re-reads this box's shared sessions without waiting for the next
// tick. Safe under any lock.
func (p *portal) refreshSoon() {
	select {
	case p.refreshCh <- struct{}{}:
	default:
	}
}

// watchOwn keeps p.own up to date while the portal is on. Polling catches
// everything that changes a listed session (rename, branch switch, busy, end)
// without a hook in each of those places.
func (p *portal) watchOwn(ctx context.Context) {
	t := time.NewTicker(p.opts.refreshEvery)
	defer t.Stop()
	for {
		p.refreshOwn()
		p.closeUnshared()
		select {
		case <-ctx.Done():
			return // the portal was left or changed, which change() logs
		case <-t.C:
		case <-p.refreshCh:
		}
	}
}

func (p *portal) refreshOwn() {
	// Outside p.mu: listing takes sessionsMu, which others hold while they
	// take p.mu.
	own, recordings := p.opts.listOwn(p), p.opts.listRecordings(p)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state.Role == portalOff {
		own, recordings = nil, nil
	}
	if len(own) > portalMaxShared {
		own = own[:portalMaxShared]
	}
	for i := range own {
		own[i].ownedBy(p.self(p.state))
	}
	if !p.ownListed || !reflect.DeepEqual(own, p.own) {
		for _, s := range p.own {
			p.wasShared[s.UUID] = true
		}
		p.own, p.ownListed = own, true
		p.changedLocked()
	}
	if !reflect.DeepEqual(recordings, p.ownRecordings) {
		p.ownRecordings = recordings
		p.changedLocked()
	}
}

// receive handles a list from the other end of l. It runs in the link's read
// loop, so it only stores.
func (p *portal) receive(l *portalLink, ctl tunnelControl) {
	switch ctl.Op {
	case "sessions":
	case "recordings":
		p.receiveRecordings(l, ctl)
		return
	default:
		return // from a newer box
	}
	list := cleanPortalSessions(ctl.Sessions)
	p.mu.Lock()
	defer p.mu.Unlock()
	if name := cleanPortalName(ctl.Name); name != "" {
		l.peer.Name = name
	}
	if p.state.Role == portalHost {
		if len(list) > portalMaxShared {
			list = list[:portalMaxShared]
		}
		for i := range list {
			list[i].ownedBy(l.peer)
		}
	}
	l.sessions, l.boxes, l.names, l.listed = list, ctl.Boxes, ctl.Names, true
	p.renameJoinedLocked()
	p.dropGoneLocked()
	p.changedLocked()
}

// outgoingLocked is the list to send over a link: a joined box sends its own
// sessions, the host everybody's and which boxes those are. That tells a
// session that ended from one whose box is away.
func (p *portal) outgoingLocked() tunnelControl {
	out := tunnelControl{Op: "sessions", Name: p.state.nameOrDefault(), Sessions: slices.Clone(p.own)}
	if p.state.Role == portalHost {
		out.Boxes = []string{p.state.BoxID}
		out.Names = map[string]string{p.state.BoxID: out.Name}
		for id, l := range p.links {
			out.Names[id] = l.peer.Name
			if l.listed {
				out.Boxes = append(out.Boxes, id)
				out.Sessions = append(out.Sessions, l.sessions...)
			}
		}
		slices.Sort(out.Boxes)
	}
	sortPortalSessions(out.Sessions)
	return out
}

func sortPortalSessions(list []portalSession) {
	sort.Slice(list, func(i, j int) bool {
		a, b := list[i], list[j]
		return strings.Join([]string{a.Box, a.Name, a.UUID}, "\x00") < strings.Join([]string{b.Box, b.Name, b.UUID}, "\x00")
	})
}

// sendLists sends the current lists over l now and after every change, until
// done closes or the link fails.
func (p *portal) sendLists(l *portalLink, done <-chan struct{}) {
	var sent [2]tunnelControl // sessions, recordings: each only when it changed
	for {
		p.mu.Lock()
		lists := [2]tunnelControl{p.outgoingLocked(), p.outgoingRecordingsLocked()}
		changed, ready, name := p.changed, p.ownListed, l.peer.Name
		p.mu.Unlock()
		// Not before our own sessions were read: an empty list means "ended".
		for i, list := range lists {
			if !ready || reflect.DeepEqual(list, sent[i]) {
				continue
			}
			if err := l.mux.writeControl(list); err != nil {
				log.Printf("team portal: could not send the list of %s to %q: %v", list.Op, name, err)
				l.mux.close()
				return
			}
			sent[i] = list
		}
		select {
		case <-done:
			return // the link ended, which its owner logs
		case <-changed:
		}
	}
}

// teamSession is a teammate's session as this box's homepage shows it.
type teamSession struct {
	portalSession
	Joined  bool `json:"joined,omitempty"`  // open here, holding a slot
	Offline bool `json:"offline,omitempty"` // open here, but its box is away
}

// teamSessionsLocked lists what the other boxes share, never this box's own,
// plus what is still open here from a box that is away.
func (p *portal) teamSessionsLocked() []teamSession {
	_, shared := p.listedLocked()
	var all []portalSession
	for _, s := range shared {
		all = append(all, s)
	}
	for id, j := range p.joined {
		if _, ok := shared[id]; !ok {
			s := j.info
			s.Box = j.box
			all = append(all, s)
		}
	}
	sortPortalSessions(all)
	out := []teamSession{}
	for _, s := range all {
		_, ok := shared[s.UUID]
		out = append(out, teamSession{s, p.joined[s.UUID] != nil, !ok})
	}
	return out
}

// hostname is the portal in use, "" when off. Sharing is recorded against it,
// so moving to another team's portal starts with nothing shared.
func (p *portal) hostname() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return portalHostname(p.state.Address)
}

// listSharedSessions is the real listOwn: live top-level sessions shared on
// this portal. A Terminal child belongs to its parent's entry.
func listSharedSessions(p *portal) []portalSession {
	hostname := p.hostname()
	if hostname == "" {
		return nil
	}
	var out []portalSession
	var workDirs, agentIDs []string
	var previewPorts []int
	sessionsMu.RLock()
	for _, sess := range sessions {
		if sess.ParentUUID != "" || !sess.sharedOn(hostname) {
			continue
		}
		sess.mu.RLock()
		out = append(out, portalSession{UUID: sess.UUID, Name: sess.Name, Assistant: sess.Assistant, Mode: sess.SessionMode})
		workDirs = append(workDirs, sess.WorkDir)
		agentIDs = append(agentIDs, sess.AgentSessionID)
		previewPorts = append(previewPorts, sess.PreviewPort)
		sess.mu.RUnlock()
	}
	sessionsMu.RUnlock()
	// Git, the agents' logs and the ports are asked after the locks are
	// released, the ports all at once so that slow ones do not add up.
	var wg sync.WaitGroup
	for i, port := range previewPorts {
		if port == 0 {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i].Preview = portListening(port)
		}()
	}
	wg.Wait()
	for i := range out {
		out[i].Repo = portalRepoLabels.get(workDirs[i])
		out[i].Busy = sessionTailBusy(out[i].Assistant, workDirs[i], agentIDs[i])
	}
	sortPortalSessions(out)
	return out
}

// sharedHere are the uuids of this box's own sessions shared on hostname, for
// the label on their cards.
func sharedHere(hostname string) []string {
	ids := []string{}
	if hostname == "" {
		return ids
	}
	sessionsMu.RLock()
	defer sessionsMu.RUnlock()
	for id, sess := range sessions {
		if sess.ParentUUID == "" && sess.sharedOn(hostname) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// portalRepoLabels saves asking git for the same folder every few seconds.
var portalRepoLabels = &repoLabelCache{m: map[string]repoLabel{}}

type repoLabel struct {
	text string
	at   time.Time
}

type repoLabelCache struct {
	mu sync.Mutex
	m  map[string]repoLabel
}

func (c *repoLabelCache) get(workDir string) string {
	c.mu.Lock()
	l, ok := c.m[workDir]
	c.mu.Unlock()
	if ok && time.Since(l.at) < 30*time.Second {
		return l.text
	}
	text := filepath.Base(workDir)
	if repoChoiceKey(workDir) != workDir { // in a git repo
		if d := deriveDefaultSessionName(workDir); d != "" {
			text = d
		}
	}
	c.mu.Lock()
	c.m[workDir] = repoLabel{text, time.Now()}
	c.mu.Unlock()
	return text
}

// repoChoiceKey names a repo by its real git directory, which all of its
// worktrees share. A folder without git is its own key.
func repoChoiceKey(dir string) string {
	dir = filepath.Clean(dir)
	out, err := gitRead(dir, "rev-parse", "--git-common-dir")
	if err != nil {
		return dir
	}
	common := strings.TrimSpace(string(out))
	if !filepath.IsAbs(common) {
		common = filepath.Join(dir, common)
	}
	if real, err := filepath.EvalSymlinks(common); err == nil {
		common = real
	}
	return common
}

// shareChoices is the last answer to "Shared on {hostname}", per portal and
// repo: hostname -> repoChoiceKey -> shared.
type shareChoices map[string]map[string]bool

func (p *portal) choicesPath() string { return filepath.Join(filepath.Dir(p.path), "choices.json") }

func (p *portal) loadChoices() shareChoices {
	c := shareChoices{}
	data, err := os.ReadFile(p.choicesPath())
	if errors.Is(err, fs.ErrNotExist) {
		return c
	}
	if err == nil {
		err = json.Unmarshal(data, &c)
	}
	if err != nil {
		log.Printf("team portal: cannot read earlier sharing choices, treating every repo as not shared: %v", err)
		return shareChoices{}
	}
	return c
}

// defaultShared is what the checkbox starts as for a repo.
func (p *portal) defaultShared(dir string) bool {
	hostname := p.hostname()
	if hostname == "" {
		return false
	}
	key := repoChoiceKey(dir)
	p.choicesMu.Lock()
	defer p.choicesMu.Unlock()
	return p.loadChoices()[hostname][key]
}

func (p *portal) rememberShared(hostname, dir string, shared bool) {
	key := repoChoiceKey(dir)
	p.choicesMu.Lock()
	defer p.choicesMu.Unlock()
	c := p.loadChoices()
	if was, ok := c[hostname][key]; ok && was == shared {
		return
	}
	if c[hostname] == nil {
		c[hostname] = map[string]bool{}
	}
	c[hostname][key] = shared
	data, err := json.MarshalIndent(c, "", "  ")
	if err == nil {
		err = os.MkdirAll(filepath.Dir(p.path), 0700)
	}
	if err == nil {
		err = atomicWriteFile(p.choicesPath(), append(data, '\n'), 0600)
	}
	if err != nil {
		log.Printf("team portal: could not remember the sharing choice for %s: %v", dir, err)
	}
}

// shareNewSession decides SharedOn for a session being created. answer is the
// dialog's checkbox ("1" or "0"); "" means nobody was asked (an agent, a fork,
// a side chat), which follows the repo's last choice.
func (p *portal) shareNewSession(answer, workDir string) (sharedOn string) {
	hostname := p.hostname()
	if hostname == "" {
		return ""
	}
	shared := answer == "1"
	if answer == "" {
		shared = p.defaultShared(workDir)
	} else {
		p.rememberShared(hostname, workDir, shared)
	}
	if !shared {
		return ""
	}
	p.refreshSoon()
	return hostname
}

// prepareSharing decides whether a session about to be created is shared, and on
// which portal. A shared one gets its own clone and home, and p.WorkDir is
// pointed there, which is what locks it (session_shared.go).
//
// Only a session with a folder still to be picked can become shared: a fork or a
// side chat runs where its original does, so it is as locked as that one.
func prepareSharing(p *SessionParams, allowCreate bool) (sharedOn string, err error) {
	if !allowCreate || p.ParentUUID != "" || p.HomepageAssistant {
		return "", nil
	}
	sessionsMu.RLock()
	_, exists := sessions[p.UUID]
	sessionsMu.RUnlock()
	if exists {
		return "", nil
	}
	repo := firstNonEmpty(p.WorkDir, p.RepoPath, workspaceDir)
	if r := sharedRootOf(repo); r != "" {
		if p.Branch != "" {
			return "", errors.New("a shared session's folder cannot get more branch folders; start from the original repo")
		}
		if err := sharingBlocked(p.Assistant); err != nil {
			return "", err
		}
		p.WorkDir = repo
		return teamPortal.shareNewSession(p.ShareAnswer, r.source()), nil
	}
	wanted := p.ShareAnswer == "1" || (p.ShareAnswer == "" && teamPortal.defaultShared(repo))
	if p.WorkDir != "" && p.ShareAnswer == "1" && teamPortal.hostname() != "" {
		return "", errors.New("not shared: this session runs in a folder that is not shared")
	}
	if teamPortal.hostname() == "" || !wanted || p.WorkDir != "" {
		if p.WorkDir == "" {
			teamPortal.shareNewSession(p.ShareAnswer, repo) // remembers an untick
		}
		return "", nil
	}
	branch := stripRemotePrefix(repo, p.Branch)
	clone := ""
	if err = sharingBlocked(p.Assistant); err == nil {
		clone, err = createSharedCheckout(p.UUID, repo, branch)
	}
	if err != nil {
		if p.ShareAnswer == "1" {
			return "", fmt.Errorf("not shared: %w", err)
		}
		// Nobody asked for it, so it need not stop the session.
		log.Printf("Session %s: starts unshared: %v", p.UUID, err)
		return "", nil
	}
	p.Branch, p.WorkDir = branch, clone
	return teamPortal.shareNewSession(p.ShareAnswer, repo), nil
}

// setSessionShared changes one running session and the repo's default. Other
// sessions keep what they have.
func (p *portal) setSessionShared(sess *Session, shared bool) {
	hostname := p.hostname()
	if hostname == "" {
		return
	}
	sess.mu.Lock()
	sess.SharedOn = ""
	if shared {
		sess.SharedOn = hostname
	}
	if sess.Metadata != nil { // its recording goes the same way
		sess.Metadata.SharedOn = sess.SharedOn
	}
	workDir := sess.WorkDir
	if r := sharedRootOf(workDir); r != "" {
		workDir = r.source()
	}
	sess.mu.Unlock()
	if err := sess.saveMetadata(); err != nil {
		log.Printf("team portal: could not save whether the recording of session %s is shared: %v", sess.UUID, err)
	}
	p.rememberShared(hostname, workDir, shared)
	p.refreshSoon()
}

// handleShareAPI backs both checkboxes. {"hostname": "", ...} = no portal, so
// no checkbox.
//
//	GET  /api/portal/share?path=<repo>                    -> default for a new session
//	GET  /api/portal/share?session=<uuid>                 -> that session
//	POST /api/portal/share?session=<uuid> {"shared": b}   -> change it
func (p *portal) handleShareAPI(w http.ResponseWriter, r *http.Request) {
	hostname := p.hostname()
	answer := func(shared bool) {
		writeJSONStatus(w, http.StatusOK, map[string]any{"hostname": hostname, "shared": shared && hostname != ""})
	}
	fail := func(code int, msg string) { writeJSONStatus(w, code, map[string]string{"error": msg}) }
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		fail(http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	id := r.URL.Query().Get("session")
	if id == "" {
		dir, ok := branchAPIRepoPath(r.URL.Query().Get("path"))
		if !ok || r.Method != http.MethodGet {
			fail(http.StatusBadRequest, "invalid path")
			return
		}
		answer(p.defaultShared(dir))
		return
	}

	sessionsMu.RLock()
	sess := sessions[id]
	if sess != nil && sess.ParentUUID != "" {
		sess = sessions[sess.ParentUUID] // a Terminal child goes with its parent
	}
	sessionsMu.RUnlock()
	if sess == nil {
		fail(http.StatusNotFound, "session not found")
		return
	}
	if r.Method == http.MethodPost {
		var body struct {
			Shared *bool `json:"shared"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&body); err != nil || body.Shared == nil {
			fail(http.StatusBadRequest, "invalid JSON body")
			return
		}
		if hostname == "" {
			fail(http.StatusConflict, "no team portal is set up on this machine")
			return
		}
		p.setSessionShared(sess, *body.Shared)
	}
	sess.mu.RLock()
	shared := sess.SharedOn == hostname
	sess.mu.RUnlock()
	answer(shared)
}
