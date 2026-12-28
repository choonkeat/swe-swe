package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

// fakeShared is a box's own shared sessions, set by the test.
type fakeShared struct {
	mu   sync.Mutex
	list []portalSession
}

func (f *fakeShared) set(names ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.list = nil
	for _, n := range names {
		f.list = append(f.list, portalSession{UUID: uuid.NewSHA1(uuid.Nil, []byte(n)).String(), Name: n,
			BoxID: "forged", Box: "forged"})
	}
}

func (f *fakeShared) opt(o *portalOptions) {
	o.listOwn = func(*portal) []portalSession {
		f.mu.Lock()
		defer f.mu.Unlock()
		return append([]portalSession(nil), f.list...)
	}
}

func teamList(p *portal) string {
	var out []string
	for _, s := range p.status().Sessions {
		out = append(out, s.Box+":"+s.Name)
	}
	return strings.Join(out, " ")
}

func TestPortalListsReachEveryBox(t *testing.T) {
	var hub, ann, ben fakeShared
	host, _ := hostTestPortal(t, "Hub", hub.opt)
	a, b := newTestPortal(t, ann.opt), newTestPortal(t, ben.opt)
	ann.set("a1") // shared before joining
	joinTestPortal(t, a, host.status().JoinLink, "Ann")
	joinTestPortal(t, b, host.status().JoinLink, "Ben")
	expect := func(what, onHub, onAnn, onBen string) {
		t.Helper()
		eventually(t, what, func() bool { return teamList(host) == onHub && teamList(a) == onAnn && teamList(b) == onBen })
	}
	expect("sent on connect", "Ann:a1", "", "Ann:a1")
	ben.set("b1")
	hub.set("h1")
	expect("everyone sees the others, not themselves", "Ann:a1 Ben:b1", "Ben:b1 Hub:h1", "Ann:a1 Hub:h1")
	ann.set("a1", "a2")
	expect("one more", "Ann:a1 Ann:a2 Ben:b1", "Ben:b1 Hub:h1", "Ann:a1 Ann:a2 Hub:h1")
	ann.set()
	expect("unshared or ended", "Ben:b1", "Ben:b1 Hub:h1", "Hub:h1")
	ben.set("b1", "b2")
	expect("still in step", "Ben:b1 Ben:b2", "Ben:b1 Ben:b2 Hub:h1", "Hub:h1")
	b.leave()
	expect("a box that left", "", "Hub:h1", "")
	dropLinks(host)
	expect("the same after reconnecting", "", "Hub:h1", "")
	host.leave()
	expect("no host, no list", "", "", "")
}

func TestCleanPortalSessions(t *testing.T) {
	id := uuid.New().String()
	got := cleanPortalSessions([]portalSession{
		{UUID: id, Name: "ok\x1b[31m", Repo: strings.Repeat("x", 500)},
		{UUID: id, Name: "twice"},
		{UUID: "../../etc", Name: "bad id"},
	})
	if len(got) != 1 || got[0].Name != "ok[31m" || len(got[0].Repo) != 80 {
		t.Errorf("got %+v", got)
	}
}

func portalTestRepo(t *testing.T) (repo, worktree string) {
	t.Helper()
	repo, worktree = filepath.Join(t.TempDir(), "repo"), filepath.Join(t.TempDir(), "wt")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", repo},
		{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "x"},
		{"-C", repo, "worktree", "add", "-q", "-b", "side", worktree},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return repo, worktree
}

func TestPortalRemembersChoicePerRepo(t *testing.T) {
	repo, worktree := portalTestRepo(t)
	plain := t.TempDir()
	p := newTestPortal(t)

	// No portal: nothing is shared, asked for or remembered.
	if p.shareNewSession("1", repo) != "" || p.defaultShared(repo) {
		t.Error("shared without a portal")
	}
	p.host("https://team.example", "")
	if p.defaultShared(repo) || p.shareNewSession("", repo) != "" {
		t.Error("a never-shared repo must start unticked")
	}

	if got := p.shareNewSession("1", repo); got != "team.example" {
		t.Errorf("ticked: %q", got)
	}
	// Its worktrees agree, and so does a session nobody was asked about.
	if !p.defaultShared(worktree) || p.shareNewSession("", worktree) != "team.example" {
		t.Error("the tick was not remembered for the repo's worktree")
	}
	if p.defaultShared(plain) {
		t.Error("another folder follows this repo's choice")
	}
	if p.shareNewSession("0", worktree) != "" || p.defaultShared(repo) || p.shareNewSession("", repo) != "" {
		t.Error("the untick was not remembered")
	}

	p.shareNewSession("1", plain)
	p2 := openTestPortal(t, p.path, fastPortalOptions())
	if !p2.defaultShared(plain) || p2.defaultShared(repo) {
		t.Error("choices were lost by a restart")
	}
	// Another team's portal starts with nothing shared; coming back restores.
	p2.host("https://other.example", "")
	if p2.defaultShared(plain) {
		t.Error("a choice for one portal applies to another")
	}
	p2.host("https://team.example", "")
	if !p2.defaultShared(plain) {
		t.Error("choice for the first portal was lost")
	}
	os.WriteFile(p2.choicesPath(), []byte("{"), 0600)
	if p2.defaultShared(plain) {
		t.Error("an unreadable file must mean not shared")
	}
}

func TestPortalShareAPIAndListing(t *testing.T) {
	repo, worktree := portalTestRepo(t)
	registerTestSession(t, "11111111-1111-4111-8111-111111111111", &Session{Name: "one", WorkDir: repo, Assistant: "x", SessionMode: "chat"})
	registerTestSession(t, "22222222-2222-4222-8222-222222222222", &Session{Name: "two", WorkDir: worktree})
	registerTestSession(t, "33333333-3333-4333-8333-333333333333", &Session{Name: "one (Terminal)", WorkDir: repo, ParentUUID: "11111111-1111-4111-8111-111111111111"})
	const one, two, child = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333"
	p := newTestPortal(t)
	call := func(method, query, body string) (int, string) {
		rec := httptest.NewRecorder()
		p.route(rec, httptest.NewRequest(method, "/api/portal/share?"+query, strings.NewReader(body)))
		return rec.Code, strings.TrimSpace(rec.Body.String())
	}
	want := func(what, method, query, body, answer string) {
		t.Helper()
		if code, got := call(method, query, body); code != 200 || got != answer {
			t.Errorf("%s: %d %s, want %s", what, code, got, answer)
		}
	}
	names := func() string {
		var out []string
		for _, s := range listSharedSessions(p) {
			out = append(out, s.Name+"|"+s.Repo+"|"+s.Mode)
		}
		return strings.Join(out, " ")
	}
	const off, no, yes = `{"hostname":"","shared":false}`, `{"hostname":"team.example","shared":false}`, `{"hostname":"team.example","shared":true}`

	want("no portal, session", "GET", "session="+one, "", off)
	want("no portal, default", "GET", "path=", "", off)
	if code, _ := call("POST", "session="+one, `{"shared":true}`); code != http.StatusConflict {
		t.Errorf("sharing with no portal: %d", code)
	}
	p.host("https://team.example", "Hub")
	want("not shared", "GET", "session="+one, "", no)
	want("tick", "POST", "session="+one, `{"shared":true}`, yes)
	want("the other running session is unchanged", "GET", "session="+two, "", no)
	if !p.defaultShared(worktree) {
		t.Error("ticking did not become the repo's default")
	}
	want("a Terminal child shows its parent's", "GET", "session="+child, "", yes)
	if got := names(); got != "one|repo|chat" {
		t.Errorf("listed: %q", got)
	}
	if got := p.status().Shared; len(got) != 1 || got[0] != one {
		t.Errorf("shared here: %v", got)
	}
	ln, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	sessionsMu.Lock()
	sessions[one].PreviewPort = ln.Addr().(*net.TCPAddr).Port
	sessionsMu.Unlock()
	if got := listSharedSessions(p); len(got) != 1 || !got[0].Preview {
		t.Errorf("its app is running: %+v", got)
	}
	ln.Close()
	if got := listSharedSessions(p); len(got) != 1 || got[0].Preview {
		t.Errorf("its app stopped: %+v", got)
	}
	want("untick through the child", "POST", "session="+child, `{"shared":false}`, no)
	if names() != "" || p.defaultShared(repo) {
		t.Errorf("after unticking: %q", names())
	}

	// A session shared on one portal is not shared on the next.
	call("POST", "session="+one, `{"shared":true}`)
	p.host("https://other.example", "")
	if got := names(); got != "" {
		t.Errorf("carried over to another portal: %q", got)
	}
	p.host("https://team.example", "")
	sessionsMu.RLock()
	sessions[one].markEnding()
	sessionsMu.RUnlock()
	if got := names(); got != "" {
		t.Errorf("an ending session is listed: %q", got)
	}

	for _, bad := range []struct {
		method, query, body string
		code                int
	}{
		{"GET", "path=/etc", "", 400},
		{"POST", "path=", `{"shared":true}`, 400},
		{"GET", "session=nope", "", 404},
		{"POST", "session=" + one, "{}", 400},
		{"DELETE", "session=" + one, "", 405},
	} {
		if code, got := call(bad.method, bad.query, bad.body); code != bad.code || !json.Valid([]byte(got)) {
			t.Errorf("%s %s: %d %s", bad.method, bad.query, code, got)
		}
	}
}

// The page compares versions to warn about a difference.
func TestPortalListsCarryVersions(t *testing.T) {
	runs := func(v string) func(*portalOptions) {
		return func(o *portalOptions) {
			o.version = v
			o.listOwn = func(*portal) []portalSession {
				// What a box claims about itself in the list does not count.
				return []portalSession{{UUID: uuid.New().String(), Name: "on " + v, Version: "claimed"}}
			}
			o.refreshEvery = time.Hour
		}
	}
	host, _ := hostTestPortal(t, "Hub", runs("3.0.0"))
	ann, ben := newTestPortal(t, runs("1.0.0")), newTestPortal(t, runs("2.0.0"))
	joinTestPortal(t, ann, host.status().JoinLink, "Ann")
	joinTestPortal(t, ben, host.status().JoinLink, "Ben")
	versions := func(p *portal) string {
		var out []string
		for _, s := range p.status().Sessions {
			out = append(out, fmt.Sprintf("%s=%s/%d", s.Box, s.Version, s.Protocol))
		}
		return strings.Join(out, " ")
	}
	for name, tc := range map[string]struct {
		p    *portal
		own  string
		want string
	}{
		"host": {host, "3.0.0", "Ann=1.0.0/2 Ben=2.0.0/2"},
		"Ann":  {ann, "1.0.0", "Ben=2.0.0/2 Hub=3.0.0/2"},
		"Ben":  {ben, "2.0.0", "Ann=1.0.0/2 Hub=3.0.0/2"},
	} {
		eventually(t, name+" sees "+tc.want, func() bool { return versions(tc.p) == tc.want })
		if got := tc.p.status().Version; got != tc.own {
			t.Errorf("%s says it runs %q", name, got)
		}
	}
}
