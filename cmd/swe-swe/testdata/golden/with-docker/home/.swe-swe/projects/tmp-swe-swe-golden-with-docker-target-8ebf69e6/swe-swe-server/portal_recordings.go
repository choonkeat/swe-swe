package main

// portal_recordings.go -- recordings of sessions that were shared on the
// portal: listed on every box while their owner's box is connected, and played
// from there. Nothing is copied.
//
// RecordingMetadata.SharedOn follows the session's box while it runs, so what
// it says after the end, a crash included, is whether the session was still
// shared then.

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io/fs"
	"log"
	"net/http"
	"net/http/httputil"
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
	if p.state.Role == portalHost {
		list = newestRecordings(list, portalMaxRecordings)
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

// recordingsTag changes when list does; "" for an empty one. The homepage asks
// for the list itself only then.
func recordingsTag(list []portalRecording) string {
	if len(list) == 0 {
		return ""
	}
	b, err := json.Marshal(list)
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

// recordingFromPath takes a /recording/ path apart: the recording it belongs
// to, and whether it is one of the playback paths.
func recordingFromPath(path string) (root string, ok bool) {
	stem, what, _ := strings.Cut(strings.TrimPrefix(path, "/recording/"), "/")
	root, child, ok := parseRecordingFilename(stem)
	if !ok || !strings.HasPrefix(path, "/recording/") {
		return "", false
	}
	switch what {
	case "", "session.log":
		return root, true
	case "chat", "chat.events.jsonl":
		if child == "" {
			return root, true
		}
	}
	return "", false
}

// serveOwnerRecording answers another box's request for a recording of ours.
func (p *portal) serveOwnerRecording(w http.ResponseWriter, r *http.Request) {
	id, ok := recordingFromPath(r.URL.Path)
	if !ok || r.Method != http.MethodGet && r.Method != http.MethodHead || !p.recordingShared(id) {
		http.NotFound(w, r)
		return
	}
	serveRecordingRoute(w, r)
}

// routeTeamRecording plays a teammate's recording under the URLs our own have,
// and reports whether r was for one. One of our own always wins. Unlike a
// session it is not opened here first and takes no slot.
func (p *portal) routeTeamRecording(w http.ResponseWriter, r *http.Request) bool {
	id, ok := recordingFromPath(r.URL.Path)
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
	(&httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host = "http", rec.BoxID
			pr.Out.Host = portalOwnerHost
			pr.Out.Header.Del("Cookie") // nothing there reads any
			pr.Out.Header.Del(portalBrowserHostHeader)
		},
		Transport:     p.transport,
		FlushInterval: -1,
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Del("Set-Cookie")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil {
				log.Printf("team portal: %s on %q: %v", r.URL.Path, rec.Box, err)
			}
			http.Error(w, "Cannot reach "+rec.Box+" through the team portal", http.StatusBadGateway)
		},
	}).ServeHTTP(w, r)
	return true
}
