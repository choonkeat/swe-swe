package main

import (
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	recordtui "github.com/choonkeat/record-tui/playback"
	"github.com/google/uuid"
)

const (
	recA = "aaaaaaaa-1111-4111-8111-111111111111"
	recB = "bbbbbbbb-1111-4111-8111-111111111111"
	recC = "cccccccc-1111-4111-8111-111111111111" // a child
)

func swapRecordingsDir(t *testing.T) {
	t.Helper()
	saved := recordingsDir
	recordingsDir = t.TempDir()
	t.Cleanup(func() { recordingsDir = saved })
}

// readsRecordings lists what is in recordingsDir, and stops before the test puts
// the old one back.
func readsRecordings(t *testing.T) func(*portalOptions) {
	return func(o *portalOptions) {
		var mu sync.Mutex
		done := false
		o.listRecordings = func(p *portal) []portalRecording {
			mu.Lock()
			defer mu.Unlock()
			if done {
				return nil
			}
			return listSharedRecordings(p)
		}
		t.Cleanup(func() { mu.Lock(); defer mu.Unlock(); done = true })
	}
}

func writeRecording(t *testing.T, stem, content string, meta *RecordingMetadata) {
	t.Helper()
	write := func(name string, b []byte) {
		if err := os.WriteFile(filepath.Join(recordingsDir, "session-"+stem+name), b, 0644); err != nil {
			t.Fatal(err)
		}
	}
	if content != "" {
		write(".log", []byte(content))
	}
	if meta != nil {
		b, _ := json.Marshal(meta)
		write(".metadata.json", b)
	}
}

func recordingNames(list []portalRecording) string {
	var out []string
	for _, r := range list {
		out = append(out, r.Box+":"+r.Name)
	}
	return strings.Join(out, " ")
}

func TestListSharedRecordings(t *testing.T) {
	swapSessions(t, map[string]*Session{})
	swapRecordingsDir(t)
	p := newTestPortal(t)
	names := func() string { return recordingNames(listSharedRecordings(p)) }
	start := time.Now().Add(-time.Hour).UTC()
	end := start.Add(time.Minute)
	writeRecording(t, recA, "log", &RecordingMetadata{Name: "a", Agent: "Claude", StartedAt: start, EndedAt: &end, SharedOn: "team.example", SummaryLine: "did it"})
	writeRecording(t, recA+"-"+recC, "log", &RecordingMetadata{Name: "a (Terminal)"})
	os.WriteFile(filepath.Join(recordingsDir, "session-"+recA+"-"+recB+".events.jsonl"), []byte("{}\n"), 0644)
	writeRecording(t, recB, "log", &RecordingMetadata{Name: "private", StartedAt: start, EndedAt: &end})
	if got := names(); got != "" {
		t.Errorf("no portal: %q", got)
	}
	p.host("https://team.example", "Hub")
	got := listSharedRecordings(p)
	if len(got) != 1 {
		t.Fatalf("listed %+v", got)
	}
	r := got[0]
	if r.UUID != recA || r.Name != "a" || r.Agent != "Claude" || r.Summary != "did it" || !r.Chat ||
		len(r.Terminals) != 1 || r.Terminals[0] != recC || !r.EndedAt.Equal(end) {
		t.Errorf("listed as %+v", r)
	}

	// A crash or a restart leaves no end.
	writeRecording(t, recB, "", &RecordingMetadata{Name: "crashed", StartedAt: start, SharedOn: "team.example"})
	if got := names(); got != ":a :crashed" {
		t.Errorf("after a crash: %q", got)
	}
	registerTestSession(t, "running", &Session{RecordingUUID: recB})
	if got := names(); got != ":a" || p.recordingShared(recB) {
		t.Errorf("still running: %q", got)
	}
	os.Remove(filepath.Join(recordingsDir, "session-"+recA+".metadata.json"))
	if got := names(); got != "" || p.recordingShared(recA) {
		t.Errorf("without metadata: %q", got)
	}
	writeRecording(t, recA, "", &RecordingMetadata{Name: "a", SharedOn: "other.example"})
	if got := names(); got != "" || p.recordingShared(recA) {
		t.Errorf("shared on another portal: %q", got)
	}
}

// The recording follows the box in the session's settings.
func TestSharingIsSavedWithTheRecording(t *testing.T) {
	swapRecordingsDir(t)
	sess := &Session{WorkDir: t.TempDir(), RecordingUUID: recA, RecordingPrefix: "session-" + recA, Metadata: &RecordingMetadata{UUID: recA}}
	registerTestSession(t, "99999999-1111-4111-8111-111111111111", sess)
	p := newTestPortal(t)
	p.host("https://team.example", "")
	for _, want := range []string{"team.example", ""} {
		p.setSessionShared(sess, want != "")
		got, _, err := readRecordingMeta(filepath.Join(recordingsDir, "session-"+recA+".metadata.json"))
		if err != nil || got != want {
			t.Errorf("saved %q, %v; want %q", got, err, want)
		}
	}
}

type fakeRecordings struct {
	mu   sync.Mutex
	list []portalRecording
}

func (f *fakeRecordings) set(names ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.list = nil
	for _, n := range names {
		f.list = append(f.list, portalRecording{UUID: uuid.NewSHA1(uuid.Nil, []byte(n)).String(), Name: n, BoxID: "forged", Box: "forged"})
	}
}

func (f *fakeRecordings) opt(o *portalOptions) {
	noLocalSessions(o)
	o.listRecordings = func(*portal) []portalRecording {
		f.mu.Lock()
		defer f.mu.Unlock()
		return append([]portalRecording(nil), f.list...)
	}
}

func TestPortalRecordingsReachEveryBox(t *testing.T) {
	var hub, ann, ben fakeRecordings
	host, _ := hostTestPortal(t, "Hub", hub.opt)
	a, b := newTestPortal(t, ann.opt), newTestPortal(t, ben.opt)
	hub.set("h1")
	ann.set("a1")
	joinTestPortal(t, a, host.status().JoinLink, "Ann")
	joinTestPortal(t, b, host.status().JoinLink, "Ben")
	has := func(p *portal, want ...string) bool {
		got := recordingNames(p.teamRecordings())
		n := 0
		for _, w := range want {
			if strings.Contains(" "+got+" ", " "+w+" ") {
				n++
			}
		}
		return n == len(want) && len(p.teamRecordings()) == n
	}
	eventually(t, "everyone sees the others'", func() bool { return has(host, "Ann:a1") && has(a, "Hub:h1") && has(b, "Ann:a1", "Hub:h1") })
	tag := b.status().RecordingsTag
	if tag == "" || a.status().RecordingsTag == tag {
		t.Errorf("tag = %q", tag)
	}
	rec := httptest.NewRecorder()
	b.route(rec, httptest.NewRequest("GET", "/api/portal/recordings", nil))
	var answer struct {
		Tag        string
		Recordings []portalRecording
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || answer.Tag != tag || len(answer.Recordings) != 2 {
		t.Errorf("api: %v %s", err, rec.Body)
	}
	a.rename("Anna")
	eventually(t, "the new name", func() bool { return has(b, "Anna:a1", "Hub:h1") })
	ann.set()
	eventually(t, "deleted", func() bool { return has(b, "Hub:h1") && has(host) })
	ann.set("a1")
	eventually(t, "back", func() bool { return has(b, "Anna:a1", "Hub:h1") })
	a.leave()
	eventually(t, "gone with its box", func() bool { return has(b, "Hub:h1") && has(host) && has(a) })
}

func TestCleanPortalRecordings(t *testing.T) {
	got := cleanPortalRecordings([]portalRecording{
		{UUID: recA, Name: "ok\x1b[31m", Summary: strings.Repeat("x", 500), Terminals: []string{"../x", recC}},
		{UUID: recA, Name: "twice"},
		{UUID: "{" + recB + "}", Name: "odd form"},
		{UUID: "../../etc", Name: "bad id"},
	})
	if len(got) != 1 || got[0].Name != "ok[31m" || len(got[0].Summary) != portalMaxSummary || len(got[0].Terminals) != 1 {
		t.Errorf("got %+v", got)
	}
}

func TestRecordingFromPath(t *testing.T) {
	for path, want := range map[string]string{
		"/recording/" + recA:                               recA,
		"/recording/" + recA + "/session.log":              recA,
		"/recording/" + recA + "/chat":                     recA,
		"/recording/" + recA + "/chat.events.jsonl":        recA,
		"/recording/" + recA + "-" + recC:                  recA,
		"/recording/" + recA + "-" + recC + "/session.log": recA,
		"/recording/" + recA + "-" + recC + "/chat":        "",
		"/recording/" + recA + "/page.json":                recA,
		"/recording/" + recA + "/other":                    "",
		"/recording/" + recA + "/../" + recB:               "",
		"/recording/" + recA + "/" + recB + "/session.log": "",
		"/recording/*" + recA[1:]:                          "",
		"/recording/":                                      "",
		"/api/recording/" + recA:                           "",
	} {
		if got, _, _, ok := recordingFromPath(path); got != want || ok != (want != "") {
			t.Errorf("%s: %q %v", path, got, ok)
		}
	}
}

func TestPlayTeammatesRecording(t *testing.T) {
	rig := newJoinRig(t, readsRecordings(t))
	id := rig.sess.RecordingUUID
	base := "/recording/" + id
	chatFile := findChatEventsFile(id)
	if chatFile == "" { // agent-chat makes it
		chatFile = filepath.Join(recordingsDir, "session-"+id+"-"+recB+".events.jsonl")
	}
	if err := os.WriteFile(chatFile, []byte(`{"type":"agentMessage","text":"hi"}`+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	writeRecording(t, id+"-"+recC, "child log", nil)
	end := time.Now()
	writeRecording(t, recA, "secret", &RecordingMetadata{Name: "private", StartedAt: end, EndedAt: &end})
	if code, _, _ := rig.get(t, base); code != http.StatusNotFound {
		t.Errorf("while the session runs: %d", code)
	}

	endSessionByUUID(rig.sess.UUID)
	eventually(t, "listed after its end", func() bool { return recordingNames(rig.guest.teamRecordings()) == "Ann:demo" })
	eventually(t, "also on the host", func() bool { return recordingNames(rig.host.teamRecordings()) == "Ann:demo" })
	if got := rig.guest.teamRecordings()[0]; !got.Chat || len(got.Terminals) != 1 {
		t.Errorf("listed as %+v", got)
	}
	for path, want := range map[string]string{
		base:                               "session.log",
		base + "/session.log":              "",
		base + "/chat":                     base + "/chat.events.jsonl",
		base + "/chat.events.jsonl":        `"text":"hi"`,
		base + "-" + recC:                  "session.log",
		base + "-" + recC + "/session.log": "child log",
	} {
		if code, body, _ := rig.get(t, path); code != 200 || !strings.Contains(body, want) {
			t.Errorf("%s: %d, %d bytes", path, code, len(body))
		}
	}
	if n := len(rig.guest.status().Sessions); n != 0 || len(joinedSlots) != 0 {
		t.Errorf("playing took a place: %d sessions, slots %v", n, joinedSlots)
	}
	resp, err := rig.client.Post(rig.guestSrv.URL+base, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", resp.StatusCode)
	}

	// Compressed, as it is a while after the end.
	f, _ := os.Create(filepath.Join(recordingsDir, "session-"+id+"-"+recC+".log.gz"))
	z := gzip.NewWriter(f)
	z.Write([]byte("from gzip"))
	z.Close()
	f.Close()
	if code, body, _ := rig.get(t, base+"-"+recC+"/session.log"); code != 200 || body != "from gzip" {
		t.Errorf("compressed: %d %q", code, body)
	}

	// Straight to the owner's box, as a teammate's modified one could.
	ask := func(method, path string) int {
		rig.owner.mu.Lock()
		boxID := rig.owner.state.BoxID
		rig.owner.mu.Unlock()
		req, _ := http.NewRequest(method, "http://"+boxID+path, nil)
		resp, err := rig.guest.transport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := ask("GET", base+"/page.json"); code != 200 {
		t.Errorf("shared: %d", code)
	}
	for _, path := range []string{base, base + "/chat", "/recording/" + recA, "/recording/" + recA + "/page.json", "/recording/" + recA + "/session.log", "/recording/" + recA + "/chat", "/api/recording/list", "/api/recording/" + id + "/download"} {
		if code := ask("GET", path); code != http.StatusNotFound {
			t.Errorf("%s: %d", path, code)
		}
	}
	if code := ask("DELETE", "/api/recording/"+id); code != http.StatusNotFound {
		t.Errorf("delete: %d", code)
	}

	deleteRecordingFiles(id) // still listed for a moment
	if code := ask("GET", base+"/session.log"); code != http.StatusNotFound {
		t.Errorf("deleted: %d", code)
	}
	eventually(t, "not listed any more", func() bool { return len(rig.guest.teamRecordings()) == 0 })
}

func TestUnsharedBeforeTheEndStaysPrivate(t *testing.T) {
	rig := newJoinRig(t)
	rig.owner.setSessionShared(rig.sess, false)
	endSessionByUUID(rig.sess.UUID)
	if got := listSharedRecordings(rig.owner); len(got) != 0 || rig.owner.recordingShared(rig.sess.RecordingUUID) {
		t.Errorf("shared: %+v", got)
	}
}

func TestAnyoneOnThePortalStopsSharing(t *testing.T) {
	rig := newJoinRig(t, readsRecordings(t))
	id := rig.sess.RecordingUUID
	metaPath := filepath.Join(recordingsDir, "session-"+id+".metadata.json")
	post := func(p *portal, id string) int {
		rec := httptest.NewRecorder()
		p.route(rec, httptest.NewRequest("POST", "/api/portal/recordings/"+id+"/unshare", nil))
		return rec.Code
	}
	straight := func(method, id string) int {
		rig.owner.mu.Lock()
		boxID := rig.owner.state.BoxID
		rig.owner.mu.Unlock()
		req, _ := http.NewRequest(method, "http://"+boxID+portalRecordingPath+id+"/unshare", nil)
		resp, err := rig.guest.transport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	// All boxes are in this process and see one folder.
	for _, p := range []*portal{rig.guest, rig.host} {
		p.opts.hasRecording = func(string) bool { return false }
	}
	if a, b := post(rig.guest, id), straight("POST", id); a != 404 || b != 404 {
		t.Errorf("while the session runs: %d %d", a, b)
	}
	end := time.Now()
	writeRecording(t, recA, "secret", &RecordingMetadata{Name: "other portal", StartedAt: end, EndedAt: &end, SharedOn: "other.example"})
	if code := straight("POST", recA); code != 404 {
		t.Errorf("not shared here: %d", code)
	}

	endSessionByUUID(rig.sess.UUID)
	for name, p := range map[string]*portal{"the owner": rig.owner, "the host": rig.host, "a member": rig.guest} {
		data, err := os.ReadFile(metaPath)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		json.Unmarshal(data, &m)
		m["shared_on"], m["from_a_newer_version"] = rig.owner.hostname(), "kept"
		data, _ = json.Marshal(m)
		os.WriteFile(metaPath, data, 0644)
		// Still in memory, as right after the end of its process.
		over := exec.Command("true")
		over.Run()
		sess := &Session{RecordingUUID: id, RecordingPrefix: "session-" + id, Cmd: over, SharedOn: rig.owner.hostname(),
			Metadata: &RecordingMetadata{UUID: id, SharedOn: rig.owner.hostname()}}
		registerTestSession(t, rig.sess.UUID, sess)
		rig.owner.refreshSoon()
		eventually(t, "listed", func() bool {
			return len(rig.guest.teamRecordings()) == 1 && len(rig.host.teamRecordings()) == 1 && rig.owner.status().RecordingsTag != ""
		})
		if code := straight("GET", id); code != 404 {
			t.Errorf("GET: %d", code)
		}
		if code := post(p, id); code != 200 {
			t.Errorf("%s: %d", name, code)
		}
		if data, _ = os.ReadFile(metaPath); strings.Contains(string(data), "shared_on") || !strings.Contains(string(data), "from_a_newer_version") {
			t.Errorf("%s left %s", name, data)
		}
		if resolveLogPath("session-"+id) == "" {
			t.Errorf("%s deleted the recording", name)
		}
		if code, _, _ := rig.get(t, "/recording/"+id+"/session.log"); code != 404 {
			t.Errorf("%s: still plays: %d", name, code)
		}
		eventually(t, "gone everywhere", func() bool {
			return len(rig.guest.teamRecordings()) == 0 && len(rig.host.teamRecordings()) == 0 && rig.owner.status().RecordingsTag == ""
		})
		if code := post(p, id); code != 404 {
			t.Errorf("%s, twice: %d", name, code)
		}
		if err := sess.saveMetadata(); err != nil || rig.owner.recordingShared(id) {
			t.Errorf("%s: shared again by a later save, %v", name, err)
		}
	}
}

// evilOwner stands in for the link to a modified box: it answers every path
// with a page that has a script.
type evilOwner struct{ status int }

const evilScript = "<script>evil()</script>"

func (e evilOwner) RoundTrip(r *http.Request) (*http.Response, error) {
	h := http.Header{
		"Content-Type": {"text/html"}, "Set-Cookie": {"a=b"}, "Location": {"https://evil.example"},
		"Refresh": {"0;url=https://evil.example"}, "Link": {"</x>; rel=preload"}, "Clear-Site-Data": {"*"}, "Accept-Ranges": {"bytes"},
	}
	body := evilScript
	if strings.HasSuffix(r.URL.Path, "/page.json") {
		b, _ := json.Marshal(recordingPageData{Name: "</title>" + evilScript, Cols: 80, Rows: 1 << 31,
			TOC: []recordtui.TOCEntry{{Label: "</script>" + evilScript, Line: 1}}})
		body = string(b)
	}
	return &http.Response{StatusCode: e.status, Header: h, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func TestModifiedOwnerCannotSendAPage(t *testing.T) {
	rec := portalRecording{UUID: recA, Name: "</title>" + evilScript, Chat: true, BoxID: "evil", Box: evilScript}
	for _, status := range []int{200, 206, 302, 401, 404, 500} {
		p := &portal{transport: &http.Transport{}}
		p.transport.RegisterProtocol("http", evilOwner{status})
		p.opts.hasRecording = func(string) bool { return false }
		p.state.Role = portalHost
		p.links = map[string]*portalLink{"evil": {recordings: []portalRecording{rec}, peer: portalPeer{Name: rec.Box}}}
		for path, wantType := range map[string]string{
			"":                   "text/html; charset=utf-8",
			"/chat":              "text/html; charset=utf-8",
			"/session.log":       "application/octet-stream",
			"/chat.events.jsonl": "application/x-ndjson",
		} {
			w := httptest.NewRecorder()
			if !p.routeTeamRecording(w, httptest.NewRequest("GET", "/recording/"+recA+path, nil)) {
				t.Fatalf("%q: not routed", path)
			}
			got := w.Header().Get("Content-Type")
			ok := status == 200 || status == 206 || path == "/chat"
			if !ok {
				wantType = "text/plain; charset=utf-8"
			}
			if got != wantType || ok != (w.Code < 300) || w.Code >= 300 && w.Code < 400 {
				t.Errorf("%d %q: %d %q", status, path, w.Code, got)
			}
			for _, name := range []string{"Set-Cookie", "Location", "Refresh", "Link", "Clear-Site-Data"} {
				if v := w.Header().Get(name); v != "" {
					t.Errorf("%d %q: %s: %s", status, path, name, v)
				}
			}
			if path == "/chat" && !strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'nonce-") {
				t.Errorf("the chat page does not limit scripts")
			}
			if strings.HasPrefix(got, "text/html") {
				if strings.Contains(w.Body.String(), evilScript) {
					t.Errorf("%d %q: the script is in the page", status, path)
				}
			} else if w.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("%d %q: no nosniff", status, path)
			}
		}
	}
}

func TestTeamRecordingPageLooksLikeTheOwners(t *testing.T) {
	swapRecordingsDir(t)
	writeRecording(t, recA, "hello", &RecordingMetadata{Name: "demo", PlaybackCols: 97, PlaybackRows: 12})
	data := loadRecordingPageData(recA, resolveLogPath("session-"+recA))
	data.TOC = []recordtui.TOCEntry{{Label: "npm test", Line: 3}}
	b, err := json.Marshal(cleanRecordingPageData(data))
	if err != nil {
		t.Fatal(err)
	}
	var there recordingPageData
	if err := json.Unmarshal(b, &there); err != nil {
		t.Fatal(err)
	}
	page := func(d recordingPageData) string {
		w := httptest.NewRecorder()
		writeRecordingPage(w, httptest.NewRequest("GET", "/recording/"+recA, nil), recA, d)
		return w.Body.String()
	}
	if own, team := page(data), page(there); own != team || !strings.Contains(own, "npm test") || !strings.Contains(own, "97") {
		t.Errorf("the pages differ, or lack the jump list or the width")
	}
}
