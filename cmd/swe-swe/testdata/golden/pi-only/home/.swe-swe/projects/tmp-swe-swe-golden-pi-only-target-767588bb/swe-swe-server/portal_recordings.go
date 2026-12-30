package main

// portal_recordings.go -- recordings of sessions that were shared on the
// portal: listed on every box while their owner's box is connected, and played
// from there. Nothing is copied.
//
// RecordingMetadata.SharedOn follows the session's box while it runs, so what
// it says after the end, a crash included, is whether the session was still
// shared then. After that anyone on the portal can stop the sharing, for
// everyone; nothing starts it again.

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	portalMaxRecordings    = 200  // of one box, the newest
	portalMaxAllRecordings = 1000 // in one list; see portalMaxMessage
	portalMaxTerminals     = 20   // of one recording
	portalMaxSummary       = 200  // characters
)

// portalRecording is one recording as other boxes see it.
type portalRecording struct {
	UUID    string    `json:"uuid"`
	Name    string    `json:"name"`
	Agent   string    `json:"agent"`
	EndedAt time.Time `json:"ended_at"`
	Summary string    `json:"summary,omitempty"`
	Chat    bool      `json:"chat,omitempty"`
	// Terminals are the uuids of its Terminal panes' recordings.
	Terminals []string `json:"terminals,omitempty"`
	// Whose it is. The host fills them in, as for portalSession.
	BoxID string `json:"box_id"`
	Box   string `json:"box"`
}

// cleanPortalRecordings makes a list from another box safe to keep.
func cleanPortalRecordings(in []portalRecording) []portalRecording {
	seen := map[string]bool{}
	out := []portalRecording{}
	for _, r := range in {
		if !isRecordingUUID(r.UUID) || seen[r.UUID] {
			continue
		}
		seen[r.UUID] = true
		r.Name, r.Agent = cleanPortalName(r.Name), cleanPortalName(r.Agent)
		r.BoxID, r.Box = cleanPortalName(r.BoxID), cleanPortalName(r.Box)
		r.Summary = cleanPortalText(r.Summary, portalMaxSummary)
		var terminals []string
		for _, id := range r.Terminals {
			if isRecordingUUID(id) && len(terminals) < portalMaxTerminals {
				terminals = append(terminals, id)
			}
		}
		r.Terminals = terminals
		out = append(out, r)
	}
	return out
}

// isRecordingUUID accepts only the plain form that is part of file names.
func isRecordingUUID(s string) bool {
	_, err := uuid.Parse(s)
	return err == nil && len(s) == 36
}

// newestRecordings sorts list, newest first, and keeps at most max.
func newestRecordings(list []portalRecording, max int) []portalRecording {
	sort.Slice(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if !a.EndedAt.Equal(b.EndedAt) {
			return a.EndedAt.After(b.EndedAt)
		}
		return a.UUID < b.UUID
	})
	return list[:min(len(list), max)]
}

// receiveRecordings handles the "recordings" op. Boxes older than it never
// send it and ignore it.
func (p *portal) receiveRecordings(l *portalLink, ctl tunnelControl) {
	list := cleanPortalRecordings(ctl.Recordings)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.staleLocked(l) {
		return
	}
	if p.state.Role == portalHost {
		list = newestRecordings(list, portalMaxRecordings)
		list = claimedLocked(p, l.peer, list, func(r portalRecording) string { return r.UUID })
	}
	l.recordings = list
	p.changedLocked()
}

// outgoingRecordingsLocked is the list to send over a link: a joined box's
// own, the host's everybody's. Names are filled in here and not on arrival, so
// a renamed box shows its new one.
func (p *portal) outgoingRecordingsLocked() tunnelControl {
	list := []portalRecording{}
	add := func(from []portalRecording, boxID, box string) {
		for _, r := range from {
			r.BoxID, r.Box = boxID, box
			list = append(list, r)
		}
	}
	add(p.ownRecordings, p.state.BoxID, p.state.nameOrDefault())
	if p.state.Role == portalHost {
		for id, l := range p.links {
			add(l.recordings, id, l.peer.Name)
		}
	}
	return tunnelControl{Op: "recordings", Recordings: newestRecordings(list, portalMaxAllRecordings)}
}

// teamRecordingsLocked lists the other boxes' recordings, newest first.
func (p *portal) teamRecordingsLocked() []portalRecording {
	var all []portalRecording
	switch p.state.Role {
	case portalHost:
		all = p.outgoingRecordingsLocked().Recordings
	case portalMember:
		if _, _, l := p.member.snapshot(); l != nil {
			all = l.recordings
		}
	}
	out := []portalRecording{}
	for _, r := range all {
		if r.BoxID != p.state.BoxID {
			out = append(out, r)
		}
	}
	return out
}

func (p *portal) teamRecordings() []portalRecording {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.teamRecordingsLocked()
}

// sharedRecordings is what the homepage shows: the other boxes' recordings,
// and which of our own have the label.
type sharedRecordings struct {
	Tag        string            `json:"tag"`
	Recordings []portalRecording `json:"recordings"`
	Own        []string          `json:"own"` // uuids
}

func (p *portal) sharedRecordingsLocked() sharedRecordings {
	out := sharedRecordings{Recordings: p.teamRecordingsLocked(), Own: []string{}}
	for _, r := range p.ownRecordings {
		out.Own = append(out.Own, r.UUID)
	}
	out.Tag = recordingsTag(out)
	return out
}

// recordingsTag changes when s does; "" for an empty one. The homepage asks
// for the lists themselves only then.
func recordingsTag(s sharedRecordings) string {
	if len(s.Recordings)+len(s.Own) == 0 {
		return ""
	}
	b, err := json.Marshal(s)
	if err != nil {
		log.Printf("team portal: cannot tag the recordings: %v", err)
		return ""
	}
	h := fnv.New64a()
	h.Write(b)
	return fmt.Sprintf("%x", h.Sum64())
}

// activeRecordings are the uuids of recordings still being made.
func activeRecordings() map[string]bool {
	active := map[string]bool{}
	sessionsMu.RLock()
	defer sessionsMu.RUnlock()
	for _, sess := range sessions {
		if sess.RecordingUUID != "" && !sess.reapable() {
			active[sess.RecordingUUID] = true
		}
	}
	return active
}

// sharedRecordingMeta caches what listSharedRecordings needs from the metadata
// files, which it looks at every few seconds.
var sharedRecordingMeta = &recordingMetaCache{m: map[string]cachedRecordingMeta{}}

type cachedRecordingMeta struct {
	mod      time.Time
	size     int64
	sharedOn string
	rec      portalRecording
}

type recordingMetaCache struct {
	mu sync.Mutex
	m  map[string]cachedRecordingMeta // by path
}

func readRecordingMeta(path string) (sharedOn string, rec portalRecording, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", rec, err
	}
	var meta RecordingMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return "", rec, err
	}
	rec = portalRecording{Name: meta.Name, Agent: meta.Agent, Summary: cleanPortalText(meta.SummaryLine, portalMaxSummary), EndedAt: meta.StartedAt}
	if meta.EndedAt != nil { // else a crash; the owner's homepage does the same
		rec.EndedAt = *meta.EndedAt
	}
	return meta.SharedOn, rec, nil
}

// get reads the files in paths that changed and forgets those not in it.
func (c *recordingMetaCache) get(paths map[string]fs.FileInfo) map[string]cachedRecordingMeta {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := make(map[string]cachedRecordingMeta, len(paths))
	for path, fi := range paths {
		e, ok := c.m[path]
		if !ok || !e.mod.Equal(fi.ModTime()) || e.size != fi.Size() {
			e = cachedRecordingMeta{mod: fi.ModTime(), size: fi.Size()}
			var err error
			// Unreadable means not shared. The file may be half written, and
			// then changes again.
			if e.sharedOn, e.rec, err = readRecordingMeta(path); err != nil && !os.IsNotExist(err) {
				log.Printf("team portal: cannot read %s, so it is not shared: %v", path, err)
			}
		}
		next[path] = e
	}
	c.m = next
	return next
}

// listSharedRecordings is the real portalOptions.listRecordings: this box's
// finished recordings whose session was shared on this portal at its end.
func listSharedRecordings(p *portal) []portalRecording {
	hostname := p.hostname()
	if hostname == "" {
		return nil
	}
	active := activeRecordings() // first: one that ends now is listed next time
	entries, err := os.ReadDir(recordingsDir)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("team portal: cannot list recordings: %v", err)
		}
		return nil
	}
	metas := map[string]fs.FileInfo{}
	hasLog := map[string]bool{}
	chats := map[string]os.DirEntry{}
	terminals := map[string][]string{}
	for _, entry := range entries {
		name, ok := strings.CutPrefix(entry.Name(), "session-")
		if !ok || entry.IsDir() {
			continue
		}
		stem, ext, _ := strings.Cut(name, ".")
		root, child, ok := parseRecordingFilename(stem)
		if !ok {
			continue
		}
		switch {
		case ext == "metadata.json" && child == "" && !active[root]:
			if fi, err := entry.Info(); err == nil {
				metas[recordingsDir+"/"+entry.Name()] = fi
			}
		case ext == "events.jsonl" && child != "":
			chats[root] = entry
		case (ext == "log" || ext == "log.gz") && child == "":
			hasLog[root] = true
		case (ext == "log" || ext == "log.gz") && !slices.Contains(terminals[root], child):
			terminals[root] = append(terminals[root], child)
		}
	}
	var out []portalRecording
	for path, m := range sharedRecordingMeta.get(metas) {
		id := strings.TrimSuffix(strings.TrimPrefix(path, recordingsDir+"/session-"), ".metadata.json")
		if m.sharedOn != hostname || !hasLog[id] {
			continue
		}
		rec := m.rec
		rec.UUID, rec.Terminals = id, terminals[id]
		if chat := chats[id]; chat != nil {
			fi, err := chat.Info()
			rec.Chat = err == nil && fi.Size() > 0
		}
		out = append(out, rec)
	}
	return newestRecordings(out, portalMaxRecordings)
}

// hasLocalRecording is the real portalOptions.hasRecording.
func hasLocalRecording(id string) bool {
	return resolveLogPath("session-"+id) != "" || findChatEventsFile(id) != ""
}

// recordingShared reads the metadata again: the list may be a moment old.
func (p *portal) recordingShared(id string) bool {
	hostname := p.hostname()
	if hostname == "" || activeRecordings()[id] {
		return false
	}
	sharedOn, _, err := readRecordingMeta(recordingsDir + "/session-" + id + ".metadata.json")
	return err == nil && sharedOn == hostname
}

// recordingMetaMu is held while a finished recording's metadata is read, changed
// and written back, so that no other change can bring back shared_on.
var recordingMetaMu sync.Mutex

var errRecordingNotShared = errors.New("this recording is not shared any more")

// unshareRecording stops sharing one of this box's finished recordings, for
// everyone. by says who asked, for the log.
func (p *portal) unshareRecording(id, by string) error {
	if !p.recordingShared(id) {
		return errRecordingNotShared
	}
	// Its session can still be in memory, and would save shared_on again.
	var sess *Session
	sessionsMu.RLock()
	for _, s := range sessions {
		if s.RecordingUUID == id && s.ParentUUID == "" {
			sess = s
		}
	}
	sessionsMu.RUnlock()
	if sess != nil {
		sess.mu.Lock()
		sess.SharedOn = ""
		if sess.Metadata != nil {
			sess.Metadata.SharedOn = ""
		}
		sess.mu.Unlock()
		sess.metadataMu.Lock() // waits for a save that is under way
		defer sess.metadataMu.Unlock()
	}
	if err := clearRecordingShared(id); err != nil {
		return err
	}
	log.Printf("team portal: recording %s is not shared any more; stopped by %s", id, by)
	p.mu.Lock()
	p.ownRecordings = slices.DeleteFunc(slices.Clone(p.ownRecordings), func(r portalRecording) bool { return r.UUID == id })
	p.changedLocked()
	p.mu.Unlock()
	p.refreshSoon()
	return nil
}

func clearRecordingShared(id string) error {
	recordingMetaMu.Lock()
	defer recordingMetaMu.Unlock()
	path := recordingsDir + "/session-" + id + ".metadata.json"
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var m map[string]json.RawMessage // keeps fields this version does not know
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	delete(m, "shared_on")
	if data, err = json.MarshalIndent(m, "", "  "); err != nil {
		return err
	}
	return atomicWriteFile(path, data, 0644)
}

// portalRecordingPath + uuid + "/unshare" exists only on links.
const portalRecordingPath = "/swe-swe-portal/recording/"

// recordingToUnshare takes "{uuid}/unshare" apart, "" if it is not that.
func recordingToUnshare(path string) string {
	id, ok := strings.CutSuffix(path, "/unshare")
	if !ok || !isRecordingUUID(id) {
		return ""
	}
	return id
}

// serveOwnerUnshare answers a teammate who stops the sharing of a recording of
// ours. Everyone on the portal may.
func (p *portal) serveOwnerUnshare(w http.ResponseWriter, r *http.Request) {
	id := recordingToUnshare(strings.TrimPrefix(r.URL.Path, portalRecordingPath))
	if id == "" || r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	by := unknownTeammate
	if name := chatSender(r.Context()); name != nil {
		by = name()
	}
	switch err := p.unshareRecording(id, fmt.Sprintf("%q", by)); {
	case errors.Is(err, errRecordingNotShared):
		http.NotFound(w, r)
	case err != nil:
		log.Printf("team portal: could not stop sharing recording %s: %v", id, err)
		http.Error(w, "could not save it", http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// handleUnshareRecording is POST /api/portal/recordings/{uuid}/unshare, for our
// own recordings and, through the portal, for everyone else's.
func (p *portal) handleUnshareRecording(w http.ResponseWriter, r *http.Request, id string) {
	fail := func(code int, msg string) { writeJSONStatus(w, code, map[string]string{"error": msg}) }
	if p.opts.hasRecording(id) {
		switch err := p.unshareRecording(id, "this machine"); {
		case errors.Is(err, errRecordingNotShared):
			fail(http.StatusNotFound, err.Error())
		case err != nil:
			log.Printf("team portal: could not stop sharing recording %s: %v", id, err)
			fail(http.StatusInternalServerError, "could not save it; see the server log")
		default:
			writeJSONStatus(w, http.StatusOK, map[string]bool{"shared": false})
		}
		return
	}
	list := p.teamRecordings()
	i := slices.IndexFunc(list, func(rec portalRecording) bool { return rec.UUID == id })
	if i < 0 {
		fail(http.StatusNotFound, errRecordingNotShared.Error())
		return
	}
	rec := list[i]
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "http://"+rec.BoxID+portalRecordingPath+id+"/unshare", nil)
	if err != nil {
		fail(http.StatusInternalServerError, "invalid machine id")
		return
	}
	req.Host = portalOwnerHost
	resp, err := p.transport.RoundTrip(req)
	if err != nil {
		log.Printf("team portal: could not ask %q to stop sharing recording %s: %v", rec.Box, id, err)
		fail(http.StatusBadGateway, "cannot reach "+rec.Box+" through the team portal")
		return
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNoContent:
		writeJSONStatus(w, http.StatusOK, map[string]bool{"shared": false})
	case http.StatusNotFound:
		fail(http.StatusNotFound, errRecordingNotShared.Error())
	default:
		fail(http.StatusBadGateway, fmt.Sprintf("%s answered %d", rec.Box, resp.StatusCode))
	}
}

// recordingFromPath takes a /recording/ path apart: the recording it belongs
// to, the uuids before the next slash, and what follows it. ok is whether it is
// one of the playback paths, or the data for one.
func recordingFromPath(path string) (root, stem, what string, ok bool) {
	rest, isRecording := strings.CutPrefix(path, "/recording/")
	stem, what, _ = strings.Cut(rest, "/")
	root, child, ok := parseRecordingFilename(stem)
	if !ok || !isRecording {
		return "", "", "", false
	}
	switch what {
	case "", "session.log", portalPageData:
		return root, stem, what, true
	case "chat", "chat.events.jsonl":
		if child == "" {
			return root, stem, what, true
		}
	}
	return "", "", "", false
}

const (
	// portalPageData, after "/recording/{uuids}/", exists only on links: the
	// recordingPageData of a terminal recording.
	portalPageData = "page.json"

	portalMaxPageData = 4 << 20 // bytes
	portalMaxTOC      = 5000    // entries
	portalMaxPlayRows = 100000  // what the player starts with anyway
)

// cleanRecordingPageData makes what another box sent safe to draw a page from.
func cleanRecordingPageData(d recordingPageData) recordingPageData {
	d.Name = cleanPortalName(d.Name)
	d.Rows = min(d.Rows, portalMaxPlayRows)
	d.TOC = slices.Clone(d.TOC[:min(len(d.TOC), portalMaxTOC)])
	for i := range d.TOC {
		d.TOC[i].Label = cleanPortalText(d.TOC[i].Label, portalMaxSummary)
	}
	return d
}

// serveOwnerRecording answers another box's request for a recording of ours,
// with data only: the other box draws the pages itself.
func (p *portal) serveOwnerRecording(w http.ResponseWriter, r *http.Request) {
	id, stem, what, ok := recordingFromPath(r.URL.Path)
	if !ok || r.Method != http.MethodGet && r.Method != http.MethodHead || !p.recordingShared(id) {
		http.NotFound(w, r)
		return
	}
	switch what {
	case "session.log", "chat.events.jsonl":
		serveRecordingRoute(w, r)
	case portalPageData:
		logPath := resolveLogPath("session-" + stem)
		if logPath == "" {
			http.NotFound(w, r)
			return
		}
		writeJSONStatus(w, http.StatusOK, cleanRecordingPageData(loadRecordingPageData(stem, logPath)))
	default:
		http.NotFound(w, r)
	}
}

// routeTeamRecording plays a teammate's recording under the URLs our own have,
// and reports whether r was for one. One of our own always wins. Unlike a
// session it is not opened here first and takes no slot.
//
// These URLs are on the address where the user is logged in, so nothing the
// other box sends may become a page there: the pages are drawn here, and the
// rest is passed on as data.
func (p *portal) routeTeamRecording(w http.ResponseWriter, r *http.Request) bool {
	id, stem, what, ok := recordingFromPath(r.URL.Path)
	if !ok {
		return false
	}
	list := p.teamRecordings()
	i := slices.IndexFunc(list, func(rec portalRecording) bool { return rec.UUID == id })
	if i < 0 || p.opts.hasRecording(id) {
		return false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return true
	}
	rec := list[i]
	switch what {
	case "":
		p.serveTeamRecordingPage(w, r, rec, stem)
	case "chat":
		if !rec.Chat {
			http.Error(w, "Chat recording not found", http.StatusNotFound)
			return true
		}
		writeChatPlaybackPage(w, id, rec.Name)
	case "chat.events.jsonl":
		p.passRecordingData(w, r, rec, "application/x-ndjson")
	case "session.log":
		p.passRecordingData(w, r, rec, "application/octet-stream")
	default:
		http.NotFound(w, r)
	}
	return true
}

// askRecordingOwner sends a request for path to rec's box. If it returns nil it
// has answered w.
func (p *portal) askRecordingOwner(w http.ResponseWriter, r *http.Request, rec portalRecording, method, path string, header http.Header) *http.Response {
	unreachable := func(err error) {
		if r.Context().Err() == nil {
			log.Printf("team portal: %s on %q: %v", path, rec.Box, err)
		}
		http.Error(w, "Cannot reach "+rec.Box+" through the team portal", http.StatusBadGateway)
	}
	req, err := http.NewRequestWithContext(r.Context(), method, "http://"+rec.BoxID+path, nil)
	if err != nil {
		unreachable(err)
		return nil
	}
	req.Host = portalOwnerHost
	if header != nil {
		req.Header = header
	}
	resp, err := p.transport.RoundTrip(req)
	if err != nil {
		unreachable(err)
		return nil
	}
	switch resp.StatusCode {
	case http.StatusOK, http.StatusPartialContent, http.StatusNotModified, http.StatusRequestedRangeNotSatisfiable:
		return resp
	case http.StatusNotFound:
		http.Error(w, "Recording not found", http.StatusNotFound)
	default:
		log.Printf("team portal: %s on %q answered %d", path, rec.Box, resp.StatusCode)
		http.Error(w, "Cannot play this recording from "+rec.Box, http.StatusBadGateway)
	}
	resp.Body.Close()
	return nil
}

func (p *portal) serveTeamRecordingPage(w http.ResponseWriter, r *http.Request, rec portalRecording, stem string) {
	resp := p.askRecordingOwner(w, r, rec, http.MethodGet, "/recording/"+stem+"/"+portalPageData, nil)
	if resp == nil {
		return
	}
	defer resp.Body.Close()
	var data recordingPageData
	if err := json.NewDecoder(io.LimitReader(resp.Body, portalMaxPageData)).Decode(&data); err != nil {
		log.Printf("team portal: page data of recording %s on %q: %v", stem, rec.Box, err)
		http.Error(w, "Cannot play this recording from "+rec.Box, http.StatusBadGateway)
		return
	}
	writeRecordingPage(w, r, stem, cleanRecordingPageData(data))
}

// passRecordingData passes a file of a teammate's recording on. Of the headers
// only those about its bytes come from there. The type is ours, and opened by
// itself the file is not a page.
func (p *portal) passRecordingData(w http.ResponseWriter, r *http.Request, rec portalRecording, contentType string) {
	header := http.Header{}
	for _, name := range []string{"Range", "If-Range", "If-Modified-Since"} {
		if v := r.Header.Get(name); v != "" {
			header.Set(name, v)
		}
	}
	resp := p.askRecordingOwner(w, r, rec, r.Method, r.URL.Path, header)
	if resp == nil {
		return
	}
	defer resp.Body.Close()
	for _, name := range []string{"Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified"} {
		if v := resp.Header.Get(name); v != "" {
			w.Header().Set(name, v)
		}
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Add("Content-Security-Policy", "sandbox")
	w.WriteHeader(resp.StatusCode)
	if _, err := io.Copy(w, resp.Body); err != nil && r.Context().Err() == nil {
		log.Printf("team portal: %s on %q broke off: %v", r.URL.Path, rec.Box, err)
	}
}
