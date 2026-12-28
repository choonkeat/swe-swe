package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// guestEditRig is a session with a stand-in for md-serve and one for the chat.
type guestEditRig struct {
	t     *testing.T
	dir   string
	sess  *Session
	mu    sync.Mutex
	shown []map[string]any
	tell  func(args map[string]any) (string, error) // if set, answers the chat's calls
	after func()                                    // runs once md-serve has saved
	say   string                                    // md-serve's answer, if not its own
}

func newGuestEditRig(t *testing.T) *guestEditRig {
	g := &guestEditRig{t: t, dir: t.TempDir()}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Base, Content string }
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &req); err != nil || r.Header.Get("Sec-Fetch-Site") != "same-origin" || r.URL.RawQuery != "edit=1" {
			w.WriteHeader(403)
			io.WriteString(w, `{"error":"no"}`)
			return
		}
		name := filepath.Join(g.dir, r.URL.Path)
		now, _ := os.ReadFile(name)
		if hashOf(now) != req.Base {
			w.WriteHeader(409)
			io.WriteString(w, `{"conflict":true}`)
			return
		}
		content := req.Content
		if strings.Contains(string(now), "\r\n") {
			content = strings.ReplaceAll(content, "\n", "\r\n")
		}
		real, _ := filepath.EvalSymlinks(name)
		os.WriteFile(real, []byte(content), 0o644)
		if g.after != nil {
			g.after()
		}
		if g.say != "" {
			io.WriteString(w, g.say)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "base": hashOf([]byte(content)), "key": "k"})
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	g.sess = &Session{UUID: "s1", WorkDir: g.dir, FilesPort: port}
	g.sess.guestEdits.tell = func(args map[string]any) (string, error) {
		if g.tell != nil {
			return g.tell(args)
		}
		if args["id"] == "" {
			return "error: a guest's edit needs an id and a path", nil
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		g.shown = append(g.shown, args)
		return "shown", nil
	}
	return g
}

func (g *guestEditRig) write(name, content string) {
	g.t.Helper()
	if err := os.WriteFile(filepath.Join(g.dir, name), []byte(content), 0o644); err != nil {
		g.t.Fatal(err)
	}
}

func (g *guestEditRig) is(name, want string) {
	g.t.Helper()
	b, err := os.ReadFile(filepath.Join(g.dir, name))
	if err != nil || string(b) != want {
		g.t.Errorf("%s is %q (%v), want %q", name, b, err, want)
	}
}

func asGuest(r *http.Request, name string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), chatSenderKey{}, func() string { return name }))
}

// save goes the way a guest's request does, from the list of what they may do.
func (g *guestEditRig) save(who, name, content string) (int, string) {
	g.t.Helper()
	now, _ := os.ReadFile(filepath.Join(g.dir, name))
	return g.saveFrom(who, name, string(now), content)
}

func (g *guestEditRig) saveFrom(who, name, base, content string) (int, string) {
	g.t.Helper()
	b, _ := json.Marshal(map[string]string{"base": hashOf([]byte(base)), "key": "k", "content": content})
	r := asGuest(httptest.NewRequest("POST", "/x?edit=1", strings.NewReader(string(b))), who)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	h := guestPane(g.sess, r, "files", "/"+name, true)
	if h == nil {
		g.t.Fatal("a guest may not save")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func (g *guestEditRig) mustSave(who, name, content string) map[string]any {
	g.t.Helper()
	if code, body := g.save(who, name, content); code != 200 || !strings.Contains(body, `"key":"k"`) {
		g.t.Fatalf("save: %d %s", code, body)
	}
	return g.last()
}

func (g *guestEditRig) last() map[string]any {
	g.t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.shown) == 0 {
		g.t.Fatal("nothing shown in the chat")
	}
	return g.shown[len(g.shown)-1]
}

func (g *guestEditRig) undo(id any) (int, string) {
	w := httptest.NewRecorder()
	handleGuestEditUndoAPI(w, httptest.NewRequest("POST", "/", nil), g.sess, id.(string))
	return w.Code, w.Body.String()
}

func TestGuestEditAndUndo(t *testing.T) {
	g := newGuestEditRig(t)
	g.write("a.md", "one\ntwo\nthree\n")
	e := g.mustSave("Ann", "a.md", "one\n2\nthree\nfour\n")
	if e["path"] != "a.md" || e["from_name"] != "Ann" || e["added"] != 2 || e["removed"] != 1 || e["can_undo"] != true ||
		e["diff"] != " one\n-two\n+2\n three\n+four\n" {
		t.Errorf("shown: %v", e)
	}
	// A second save soon after is the same edit, against the first content.
	again := g.mustSave("Ann", "a.md", "ONE\n2\nthree\nfour\n")
	if again["id"] != e["id"] || again["added"] != 3 || again["removed"] != 2 {
		t.Errorf("second save: %v", again)
	}
	if code, body := g.undo(e["id"]); code != 204 {
		t.Fatalf("undo: %d %s", code, body)
	}
	g.is("a.md", "one\ntwo\nthree\n")
	if l := g.last(); l["undone"] != true || l["can_undo"] != false || l["id"] != e["id"] || l["diff"] != again["diff"] {
		t.Errorf("after undo: %v", l)
	}
	// Undo twice changes nothing; a save after it is a new edit.
	g.write("a.md", "one\ntwo\nthree\n")
	if code, _ := g.undo(e["id"]); code != 204 {
		t.Errorf("undo again: %d", code)
	}
	if n := g.mustSave("Ann", "a.md", "new\n"); n["id"] == e["id"] {
		t.Error("a save after Undo joined the undone edit")
	}
	if code, _ := g.undo("nope"); code != 404 {
		t.Errorf("undo of an unknown edit: %d", code)
	}
}

func TestGuestEditSaysWho(t *testing.T) {
	g := newGuestEditRig(t)
	g.write("a.md", "a\n")
	edits := &g.sess.guestEdits
	c1, c2 := &websocket.Conn{}, &websocket.Conn{}
	box := func() string { return "Ann's laptop" }
	i := 0
	who := func(want string) {
		t.Helper()
		i++
		if e := g.mustSave("Ann's laptop", "a.md", strconv.Itoa(i)); e["from_name"] != want {
			t.Errorf("from %v, want %s", e["from_name"], want)
		}
	}
	who("Ann's laptop")
	edits.learn(c1, box, []byte(`{"type":"message","text":"\"profile\"","id":"x","name":"y"}`))
	who("Ann's laptop")
	edits.learn(c1, box, []byte(`{"type":"profile","id":"p1","name":"Ann"}`))
	who("Ann")
	edits.learn(c2, func() string { return "Ben's laptop" }, []byte(`{"type":"profile","id":"p2","name":"Ben"}`))
	who("Ann")
	edits.learn(c2, box, []byte(`{"type":"profile","id":"p1","name":"Ann"}`)) // a second tab
	who("Ann")
	edits.learn(c2, box, []byte(`{"type":"profile","id":"p2","name":"Ben"}`))
	who("Ann's laptop")
	edits.forget(c2)
	who("Ann")
}

func TestGuestEditsThatDoNotJoin(t *testing.T) {
	g := newGuestEditRig(t)
	g.write("a.md", "0\n")
	first := g.mustSave("Ann", "a.md", "1\n")
	second := g.mustSave("Ben", "a.md", "2\n")
	third := g.mustSave("Ann", "a.md", "3\n")
	g.write("a.md", "the agent\n")
	fourth := g.mustSave("Ann", "a.md", "4\n")
	g.sess.guestEdits.list[3].saved = time.Now().Add(-guestEditGroup - time.Second)
	fifth := g.mustSave("Ann", "a.md", "5\n")
	ids := map[any]bool{}
	for _, e := range []map[string]any{first, second, third, fourth, fifth} {
		ids[e["id"]] = true
	}
	if len(ids) != 5 {
		t.Errorf("%d edits, want 5", len(ids))
	}
	// Only the latest can go first; then the one before it.
	if code, body := g.undo(fourth["id"]); code != 409 || !strings.Contains(body, "changed since") {
		t.Errorf("undo under a later edit: %d %s", code, body)
	}
	g.is("a.md", "5\n")
	for _, e := range []map[string]any{fifth, fourth} {
		if code, body := g.undo(e["id"]); code != 204 {
			t.Errorf("undo: %d %s", code, body)
		}
	}
	g.is("a.md", "the agent\n")
	if code, _ := g.undo(third["id"]); code != 409 {
		t.Errorf("undo past the agent's change: %d", code)
	}
	os.Remove(filepath.Join(g.dir, "a.md"))
	if code, _ := g.undo(second["id"]); code != 409 {
		t.Errorf("undo in a deleted file: %d", code)
	}
}

func TestGuestEditKeepsTheFileAsItWas(t *testing.T) {
	g := newGuestEditRig(t)
	g.write("win.txt", "a\r\nb\r\n")
	os.Chmod(filepath.Join(g.dir, "win.txt"), 0o750)
	e := g.mustSave("Ann", "win.txt", "a\nc\n")
	if e["diff"] != " a\n-b\n+c\n" {
		t.Errorf("diff: %q", e["diff"])
	}
	g.is("win.txt", "a\r\nc\r\n")
	g.undo(e["id"])
	g.is("win.txt", "a\r\nb\r\n")
	if info, _ := os.Stat(filepath.Join(g.dir, "win.txt")); info.Mode().Perm() != 0o750 {
		t.Errorf("mode: %v", info.Mode())
	}
	left, _ := filepath.Glob(filepath.Join(g.dir, ".*"))
	if len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}

	// Back to the start by hand: nothing to undo. No change: nothing to show.
	g.mustSave("Ann", "win.txt", "x\n")
	if e := g.mustSave("Ann", "win.txt", "a\nb\n"); e["can_undo"] != false && e["added"] != 0 {
		t.Errorf("back to the start: %v", e)
	}
	n := len(g.shown)
	g.mustSave("Ann", "win.txt", "a\nb\n")
	if len(g.shown) != n {
		t.Error("a save without a change was shown")
	}
}

func TestGuestSaveRefused(t *testing.T) {
	g := newGuestEditRig(t)
	outside := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(outside, []byte("s\n"), 0o644)
	os.Symlink(outside, filepath.Join(g.dir, "link"))
	os.Symlink(filepath.Dir(outside), filepath.Join(g.dir, "dir"))
	os.Mkdir(filepath.Join(g.dir, "sub"), 0o755)
	g.write("big", strings.Repeat("x", guestEditMaxFile+1))
	g.write("a.md", "a\n")
	for _, name := range []string{"link", "dir/secret", "../" + filepath.Base(filepath.Dir(outside)) + "/secret", "sub", "missing", "big"} {
		if code, body := g.save("Ann", name, "hacked\n"); code < 400 || !strings.Contains(body, `"error"`) {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if b, _ := os.ReadFile(outside); string(b) != "s\n" {
		t.Errorf("outside: %q", b)
	}
	// What md-serve refuses reaches the guest as it is.
	if code, body := g.saveFrom("Ann", "a.md", "old\n", "b\n"); code != 409 || !strings.Contains(body, "conflict") {
		t.Errorf("conflict: %d %s", code, body)
	}
	g.is("a.md", "a\n")
	if len(g.shown) != 0 {
		t.Errorf("shown: %v", g.shown)
	}

	// A link inside the folder is the file it leads to.
	os.Symlink("a.md", filepath.Join(g.dir, "in"))
	if e := g.mustSave("Ann", "in", "b\n"); e["path"] != "a.md" {
		t.Errorf("path: %v", e["path"])
	}
}

func TestGuestSaveNeedsTheChat(t *testing.T) {
	g := newGuestEditRig(t)
	g.write("a.md", "a\n")
	saved := false
	g.after = func() { saved = true }
	g.tell = func(map[string]any) (string, error) { return "", errors.New("unknown tool") }
	if code, body := g.save("Ann", "a.md", "b\n"); code != 503 || !strings.Contains(body, "Not saved") || saved {
		t.Errorf("an older chat: %d %s, saved %v", code, body, saved)
	}
	for _, answer := range []error{nil, errors.New("gone")} {
		g.tell = func(args map[string]any) (string, error) {
			if args["id"] == "" {
				return "error: needs an id", nil
			}
			return "error: no", answer
		}
		if code, _ := g.save("Ann", "a.md", "b\n"); code != 503 {
			t.Errorf("a chat that fails: %d", code)
		}
		g.is("a.md", "a\n")
	}
	// Somebody else was faster: their content stays.
	g.after = func() { g.write("a.md", "the agent\n") }
	g.save("Ann", "a.md", "b\n")
	g.is("a.md", "the agent\n")

	// md-serve wrote the file and did not say so.
	g.tell, g.after, g.say = nil, nil, "not json"
	if code, _ := g.save("Ann", "a.md", "b\n"); code != 502 {
		t.Errorf("a broken answer: %d", code)
	}
	g.is("a.md", "the agent\n")
	if len(g.sess.guestEdits.list) != 0 || len(g.shown) != 0 {
		t.Error("a save that was taken back is kept")
	}
	if g.sess.guestEdits.tell = nil; g.sess.guestEdits.canTell(g.sess) == nil {
		t.Error("a session without a chat takes edits")
	}
}

func TestGuestEditsForgetTheOldest(t *testing.T) {
	g := newGuestEditRig(t)
	size := guestEditMaxFile - 10
	var first map[string]any
	for i := 0; i < 22; i++ {
		name := "f" + strconv.Itoa(i)
		g.write(name, strings.Repeat("x", size))
		if e := g.mustSave("Ann", name, "small\n"); i == 0 {
			first = e
		}
	}
	total := 0
	for _, e := range g.sess.guestEdits.list {
		total += e.size()
	}
	if total > guestEditMaxKept || len(g.sess.guestEdits.list) < 15 {
		t.Errorf("%d edits, %d bytes", len(g.sess.guestEdits.list), total)
	}
	lost := false
	for _, e := range g.shown {
		lost = lost || e["id"] == first["id"] && e["can_undo"] == false && e["undone"] == false
	}
	if !lost {
		t.Error("the chat still offers Undo for the oldest")
	}
	if code, body := g.undo(first["id"]); code != 404 || !strings.Contains(body, "too old") {
		t.Errorf("undo of the oldest: %d %s", code, body)
	}
}

func TestTwoGuestsAtOnce(t *testing.T) {
	g := newGuestEditRig(t)
	g.write("a.md", "start\n")
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, _ := g.saveFrom("Guest "+strconv.Itoa(i), "a.md", "start\n", strconv.Itoa(i)+"\n")
			mu.Lock()
			codes[code]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	if codes[200] != 1 || codes[409] != 7 || len(g.shown) != 1 {
		t.Errorf("answers %v, %d shown", codes, len(g.shown))
	}
	g.undo(g.last()["id"])
	g.is("a.md", "start\n")
}

func TestOnlyTheUserUndoes(t *testing.T) {
	g := newGuestEditRig(t)
	g.write("a.md", "a\n")
	id := g.mustSave("Ann", "a.md", "b\n")["id"].(string)
	w := httptest.NewRecorder()
	handleGuestEditUndoAPI(w, asGuest(httptest.NewRequest("POST", "/", nil), "Ann"), g.sess, id)
	if w.Code != 404 {
		t.Errorf("guest: %d", w.Code)
	}
	w = httptest.NewRecorder()
	handleGuestEditUndoAPI(w, httptest.NewRequest("GET", "/", nil), g.sess, id)
	if w.Code != 405 {
		t.Errorf("GET: %d", w.Code)
	}
	g.is("a.md", "b\n")
	for p, want := range map[string]bool{
		"/api/session/s/guest-edits/1/undo": true, "/api/session/s/guest-edits/1": false,
		"/api/session/s/guest-edits/1/undo/x": false, "/api/session/s/x/1/undo": false, "/x/session/s/guest-edits/1/undo": false,
	} {
		if s, e, ok := guestEditPath(p); ok != want || ok && (s != "s" || e != "1") {
			t.Errorf("%s: %q %q %v", p, s, e, ok)
		}
	}
}

func TestLineDiff(t *testing.T) {
	many := strings.Repeat("a\nb\n", 3000)
	for _, c := range []struct {
		a, b, diff     string
		added, removed int
	}{
		{"", "", "", 0, 0},
		{"", "x\n", "+x\n", 1, 0},
		{"x\n", "", "-x\n", 0, 1},
		{"x", "x\n", "-x\n+x\n", 1, 1},
		{"1\n2\n3\n4\n5\n6\n7\n8\n9\n", "0\n2\n3\n4\n5\n6\n7\n8\n0\n", "-1\n+0\n 2\n 3\n...\n 7\n 8\n-9\n+0\n", 2, 2},
		{"a\nb\nc\n", "b\nc\nd\n", "-a\n b\n c\n+d\n", 1, 1},
	} {
		if d, x, y := lineDiff(c.a, c.b); d != c.diff || x != c.added || y != c.removed {
			t.Errorf("%q -> %q: %q +%d -%d", c.a, c.b, d, x, y)
		}
	}
	if d, x, y := lineDiff(many, strings.ReplaceAll(many, "a", "c")); x == 0 || x != y || len(d) != guestEditMaxDiff+1 {
		t.Errorf("a large change: +%d -%d, %d bytes", x, y, len(d))
	}
}
