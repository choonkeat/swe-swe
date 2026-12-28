package main

// portal_guest_edit.go -- guests edit files; the user sees it and can undo it.
//
// md-serve does the saving, with its own checks. This keeps what a file was
// before, tells the chat, and puts the file back when the user asks. A save
// that the chat cannot show is taken back: no guest changes a file unseen.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	guestEditMaxFile = 1 << 20 // md-serve's own limit
	guestEditMaxBody = 8 * guestEditMaxFile
	guestEditMaxKept = 20 << 20 // memory, per session
	guestEditMaxDiff = 32 << 10 // agent-chat's own limit
	guestEditGroup   = 5 * time.Minute
	guestEditTimeout = 15 * time.Second
	guestEditContext = 2       // unchanged lines around a change
	guestEditMaxCmp  = 4 << 20 // cells; more than this shows as all new
)

var errChangedSince = errors.New("This file has changed since, so it was left as it is.")

var guestEditClient = &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 4, IdleConnTimeout: 90 * time.Second}}

// guestEdit is one or more saves of one file by one guest, with nothing in
// between.
type guestEdit struct {
	id     string
	guest  chatGuest
	real   string // the file, links resolved
	path   string // the same, below the session's folder
	old    []byte
	result string // hash of what the last save left
	saved  time.Time
	undone bool

	added, removed int
	diff           string
}

// size is about what the edit takes in memory.
func (e *guestEdit) size() int { return len(e.old) + len(e.diff) + 512 }

// chatGuest is a person as their page told the chat, or just their machine.
type chatGuest struct {
	id, name string
	box      func() string
}

// guestEdits are a session's edits, oldest first.
type guestEdits struct {
	mu   sync.Mutex // held through a save or an undo, so they do not mix
	list []*guestEdit

	peopleMu sync.Mutex
	people   map[*websocket.Conn]chatGuest // who has the chat open

	// tell shows an edit in the chat; nil means the real chat. For tests.
	tell func(args map[string]any) (string, error)
}

func isGuestSave(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Query().Get("edit") == "1"
}

func hashOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// insideFolder resolves name, and refuses what is not a file in folder.
func insideFolder(folder, name string) (real, rel string, err error) {
	root, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return "", "", err
	}
	if real, err = filepath.EvalSymlinks(name); err != nil {
		return "", "", err
	}
	if rel, err = filepath.Rel(root, real); err != nil {
		return "", "", err
	}
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return "", "", errors.New("outside the session's folder")
	}
	if info, err := os.Stat(real); err != nil || !info.Mode().IsRegular() {
		return "", "", errors.New("not a file")
	}
	return real, rel, nil
}

func readUpTo(name string, limit int64) ([]byte, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = errors.New("too large")
	}
	return b, err
}

// replaceFileContent swaps in the content in one step; permissions stay.
func replaceFileContent(name string, content []byte) error {
	info, err := os.Stat(name)
	if err != nil {
		return err
	}
	probe, err := os.OpenFile(name, os.O_WRONLY, 0) // a read-only file stays one
	if err != nil {
		return err
	}
	probe.Close()
	tmp, err := os.CreateTemp(filepath.Dir(name), ".swe-swe-undo-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // a no-op once renamed
	_, err = tmp.Write(content)
	if err == nil {
		err = tmp.Chmod(info.Mode().Perm())
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), name)
}

// putBack writes old over name if name still is what the hash says.
func putBack(folder, name, result string, old []byte) error {
	real, _, err := insideFolder(folder, name)
	if err != nil || real != name {
		return errChangedSince
	}
	now, err := readUpTo(name, guestEditMaxFile)
	if err != nil || hashOf(now) != result {
		return errChangedSince
	}
	return replaceFileContent(name, old)
}

// serveGuestSave takes the place of md-serve's own save for a guest. p is the
// file's path below the Files pane.
func serveGuestSave(sess *Session, w http.ResponseWriter, r *http.Request, p string) {
	reply := func(code int, body []byte) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		w.Write(body)
	}
	refuse := func(code int, msg string) {
		b, _ := json.Marshal(map[string]string{"error": msg}) // strings always encode
		reply(code, b)
	}

	// Before the lock: a slow line must not hold up everybody else.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, guestEditMaxBody))
	if err != nil {
		refuse(http.StatusRequestEntityTooLarge, "Too large to save here.")
		return
	}
	var req struct {
		Base    string `json:"base"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		refuse(http.StatusBadRequest, "Could not read the save request.")
		return
	}
	p = path.Clean("/" + p)
	folder := sess.effectiveWorkDir()

	edits := &sess.guestEdits
	guest := edits.who(r.Context())
	edits.mu.Lock()
	defer edits.mu.Unlock()

	real, rel, err := insideFolder(folder, filepath.Join(folder, filepath.FromSlash(p)))
	if err != nil {
		refuse(http.StatusForbidden, "This file cannot be edited here.")
		return
	}
	old, err := readUpTo(real, guestEditMaxFile)
	if err != nil {
		refuse(http.StatusUnprocessableEntity, "This file cannot be edited here.")
		return
	}
	if err := edits.canTell(sess); err != nil {
		log.Printf("Session %s: refused a guest's save: %v", sess.UUID, err)
		refuse(http.StatusServiceUnavailable, "Not saved: the session's chat cannot show your edit to the others.")
		return
	}

	// The guest may be gone by now; the save is finished all the same.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), guestEditTimeout)
	defer cancel()
	code, answer, err := saveWithMdServe(ctx, sess.FilesPort, p, r.Header.Get("Sec-Fetch-Site"), body)
	if err != nil {
		log.Printf("Session %s: a guest's save failed: %v", sess.UUID, err)
	}
	var saved struct {
		OK   bool   `json:"ok"`
		Base string `json:"base"`
	}
	if err == nil && code == http.StatusOK {
		err = json.Unmarshal(answer, &saved)
	}
	if err != nil {
		// Whether it was written is unknown, so make sure it was not.
		if now, rerr := readUpTo(real, guestEditMaxFile); rerr == nil && !bytes.Equal(now, old) && sameText(now, req.Content) {
			if perr := putBack(folder, real, hashOf(now), old); perr != nil {
				log.Printf("Session %s: %s was changed by a guest and could not be put back: %v", sess.UUID, rel, perr)
			}
		}
		refuse(http.StatusBadGateway, "Could not save. Try again.")
		return
	}
	if !saved.OK || saved.Base == hashOf(old) {
		reply(code, answer) // refused, or nothing changed
		return
	}

	e := edits.lastOf(real)
	if e == nil || e.undone || e.guest.id != guest.id || e.result != hashOf(old) || time.Since(e.saved) > guestEditGroup {
		e = &guestEdit{id: randomHex(8), guest: guest, real: real, path: rel, old: old}
	}
	next := *e
	next.guest = guest // they may have a new name
	next.result, next.saved = saved.Base, time.Now()
	next.diff, next.added, next.removed = lineDiff(string(next.old), req.Content)
	if err := edits.show(sess, &next, next.result != hashOf(next.old)); err != nil {
		log.Printf("Session %s: taking back a guest's save of %s, the chat did not show it: %v", sess.UUID, rel, err)
		if err := putBack(folder, real, saved.Base, old); err != nil {
			log.Printf("Session %s: %s was changed by a guest and could not be put back: %v", sess.UUID, rel, err)
		}
		refuse(http.StatusServiceUnavailable, "Not saved: the session's chat cannot show your edit to the others.")
		return
	}
	edits.keep(sess, &next)
	reply(code, answer)
}

// sameText compares apart from line endings, which md-serve sets.
func sameText(a []byte, b string) bool {
	return strings.ReplaceAll(string(a), "\r\n", "\n") == strings.ReplaceAll(b, "\r\n", "\n")
}

func saveWithMdServe(ctx context.Context, port int, p, fetchSite string, body []byte) (int, []byte, error) {
	u := url.URL{Scheme: "http", Host: fmt.Sprintf("localhost:%d", port), Path: p, RawQuery: "edit=1"}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if fetchSite != "" { // md-serve's check that its own page asks
		req.Header.Set("Sec-Fetch-Site", fetchSite)
	}
	resp, err := guestEditClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, answer, err
}

// learn notes the profile in what a guest's page sends the chat. It is their own
// word, as everywhere in the chat; the machine is not.
func (g *guestEdits) learn(c *websocket.Conn, box func() string, msg []byte) {
	if len(msg) > 256<<10 || !bytes.Contains(msg, []byte(`"profile"`)) {
		return
	}
	var m struct{ Type, ID, Name string }
	if json.Unmarshal(msg, &m) != nil || m.Type != "profile" || m.ID == "" || strings.TrimSpace(m.Name) == "" {
		return
	}
	g.peopleMu.Lock()
	defer g.peopleMu.Unlock()
	if g.people == nil {
		g.people = map[*websocket.Conn]chatGuest{}
	}
	g.people[c] = chatGuest{id: m.ID, name: m.Name, box: box}
}

func (g *guestEdits) forget(c *websocket.Conn) {
	g.peopleMu.Lock()
	defer g.peopleMu.Unlock()
	delete(g.people, c)
}

// who sent a request: the one person of that machine in the chat. With none, or
// several, it is known only which machine.
func (g *guestEdits) who(ctx context.Context) chatGuest {
	box := unknownTeammate
	if name := chatSender(ctx); name != nil {
		box = name()
	}
	g.peopleMu.Lock()
	defer g.peopleMu.Unlock()
	var found chatGuest
	for _, p := range g.people {
		if p.box() != box {
			continue
		}
		if found.id != "" && found.id != p.id {
			return chatGuest{id: "box:" + box, name: box}
		}
		found = p
	}
	if found.id == "" {
		return chatGuest{id: "box:" + box, name: box}
	}
	return found
}

func (g *guestEdits) lastOf(real string) *guestEdit {
	for i := len(g.list) - 1; i >= 0; i-- {
		if g.list[i].real == real {
			return g.list[i]
		}
	}
	return nil
}

// keep stores e, in place of the edit it adds to. The oldest edits go when they
// take too much room; the chat then shows them without Undo.
func (g *guestEdits) keep(sess *Session, e *guestEdit) {
	var kept []*guestEdit
	total := e.size()
	for _, x := range g.list {
		if x.id != e.id {
			kept = append(kept, x)
			total += x.size()
		}
	}
	g.list = append(kept, e)
	for total > guestEditMaxKept && len(g.list) > 1 {
		gone := g.list[0]
		total -= gone.size()
		g.list[0] = nil
		g.list = g.list[1:]
		if gone.undone {
			continue
		}
		if err := g.show(sess, gone, false); err != nil {
			log.Printf("Session %s: the chat still offers Undo for edit %s: %v", sess.UUID, gone.id, err)
		}
	}
}

// canTell asks, without showing anything, whether the chat knows guests' edits:
// one that does complains about the empty id in the tool's answer, an older one
// says that there is no such tool.
func (g *guestEdits) canTell(sess *Session) error {
	_, err := g.call(sess, map[string]any{"id": "", "path": "", "added": 0, "removed": 0})
	return err
}

// show puts e in the chat, or replaces what the chat shows for it.
func (g *guestEdits) show(sess *Session, e *guestEdit, canUndo bool) error {
	answer, err := g.call(sess, map[string]any{
		"id": e.id, "path": e.path, "added": e.added, "removed": e.removed, "diff": e.diff,
		"undone": e.undone, "can_undo": canUndo, "from_name": e.guest.name, "from_id": e.guest.id,
	})
	if err == nil && answer != "shown" {
		err = fmt.Errorf("agent-chat answered %q", answer)
	}
	return err
}

func (g *guestEdits) call(sess *Session, args map[string]any) (string, error) {
	if g.tell != nil {
		return g.tell(args)
	}
	if sess.AgentChatPort == 0 {
		return "", errors.New("this session has no chat")
	}
	ctx, cancel := context.WithTimeout(context.Background(), guestEditTimeout)
	defer cancel()
	return callAgentChatOrchestratorContext(ctx, sess.AgentChatPort, "guest_edit", args)
}

// handleGuestEditUndoAPI is POST /api/session/{uuid}/guest-edits/{id}/undo, for
// the user. It is not among ownerSessionActions, so guests get a 404.
func handleGuestEditUndoAPI(w http.ResponseWriter, r *http.Request, sess *Session, id string) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if sess == nil || isGuest(r.Context()) {
		http.Error(w, "Session not found", http.StatusNotFound)
		return
	}
	g := &sess.guestEdits
	g.mu.Lock()
	defer g.mu.Unlock()
	i := slices.IndexFunc(g.list, func(e *guestEdit) bool { return e.id == id })
	if i < 0 {
		http.Error(w, "This edit is too old to undo.", http.StatusNotFound)
		return
	}
	e := g.list[i]
	if !e.undone {
		err := putBack(sess.effectiveWorkDir(), e.real, e.result, e.old)
		if errors.Is(err, errChangedSince) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if err != nil {
			log.Printf("Session %s: undoing a guest's edit of %s failed: %v", sess.UUID, e.path, err)
			http.Error(w, "Could not undo: the file could not be written.", http.StatusInternalServerError)
			return
		}
		e.undone, e.old = true, nil
	}
	if err := g.show(sess, e, false); err != nil {
		log.Printf("Session %s: the chat does not show that edit %s was undone: %v", sess.UUID, e.id, err)
		http.Error(w, "The file is back as it was, but the chat could not show that.", http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// guestEditPath splits /api/session/{uuid}/guest-edits/{id}/undo.
func guestEditPath(p string) (session, edit string, ok bool) {
	parts := strings.Split(p, "/")
	if len(parts) != 7 || parts[1] != "api" || parts[2] != "session" || parts[4] != "guest-edits" || parts[6] != "undo" {
		return "", "", false
	}
	return parts[3], parts[5], true
}

// lineDiff returns the changed lines, marked + and -, with a few around them,
// and how many were added and removed. Line endings do not count.
func lineDiff(before, after string) (diff string, added, removed int) {
	split := func(s string) []string {
		lines := strings.SplitAfter(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
		if lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
		return lines
	}
	a, b := split(before), split(after)
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	type row struct {
		mark byte
		text string
	}
	var rows []row
	for _, l := range a[:head] {
		rows = append(rows, row{' ', l})
	}
	x, y := a[head:len(a)-tail], b[head:len(b)-tail]
	// common[i*w+j] is how many lines x[i:] and y[j:] have in common.
	w := len(y) + 1
	var common []int32
	if (len(x)+1)*w <= guestEditMaxCmp {
		common = make([]int32, (len(x)+1)*w)
		for i := len(x) - 1; i >= 0; i-- {
			for j := len(y) - 1; j >= 0; j-- {
				if x[i] == y[j] {
					common[i*w+j] = common[(i+1)*w+j+1] + 1
				} else {
					common[i*w+j] = max(common[(i+1)*w+j], common[i*w+j+1])
				}
			}
		}
	}
	for i, j := 0, 0; i < len(x) || j < len(y); {
		switch {
		case common != nil && i < len(x) && j < len(y) && x[i] == y[j]:
			rows = append(rows, row{' ', x[i]})
			i, j = i+1, j+1
		case i < len(x) && (common == nil || j == len(y) || common[(i+1)*w+j] >= common[i*w+j+1]):
			rows = append(rows, row{'-', x[i]})
			i, removed = i+1, removed+1
		default:
			rows = append(rows, row{'+', y[j]})
			j, added = j+1, added+1
		}
	}
	for _, l := range a[len(a)-tail:] {
		rows = append(rows, row{' ', l})
	}

	show := make([]bool, len(rows))
	for i, r := range rows {
		if r.mark != ' ' {
			for k := max(0, i-guestEditContext); k <= min(len(rows)-1, i+guestEditContext); k++ {
				show[k] = true
			}
		}
	}
	var out strings.Builder
	last := -1
	for i, r := range rows {
		if !show[i] {
			continue
		}
		if last >= 0 && last != i-1 {
			out.WriteString("...\n")
		}
		last = i
		out.WriteByte(r.mark)
		out.WriteString(strings.TrimSuffix(r.text, "\n"))
		out.WriteByte('\n')
		if out.Len() > guestEditMaxDiff {
			// One byte over is enough for agent-chat to say that it is cut.
			return strings.ToValidUTF8(out.String()[:guestEditMaxDiff+1], "?"), added, removed
		}
	}
	return out.String(), added, removed
}
