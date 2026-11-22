package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// recordingMux stands in for a session's SessionMux and records which
// session's mux served each request, and at what path.
func recordingMux(name string, got *[]string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*got = append(*got, name+" "+r.URL.Path)
	})
}

// TestShellOpenReroutesToParent -- xdg-open typed in the Terminal pane runs in
// a shell sub-session whose own preview hub nobody watches; the open must
// land on the parent session's proxy, where the visible page listens.
func TestShellOpenReroutesToParent(t *testing.T) {
	const parentUUID = "open-parent"
	const childUUID = "open-child"
	const openSuffix = "/preview/__agent-reverse-proxy-debug__/open"
	var got []string

	parent := &Session{Assistant: "claude", SessionMux: recordingMux("parent", &got)}
	registerTestSession(t, parentUUID, parent)
	child := &Session{Assistant: "shell", ParentUUID: parentUUID, SessionMux: recordingMux("child", &got)}
	registerTestSession(t, childUUID, child)
	orphan := &Session{Assistant: "shell", ParentUUID: "gone", SessionMux: recordingMux("orphan", &got)}
	registerTestSession(t, "open-orphan", orphan)

	srv := httptest.NewServer(http.HandlerFunc(handleProxyRoute))
	defer srv.Close()

	cases := []struct {
		path string
		want string
	}{
		// shell child open -> parent's proxy, at the parent's path
		{"/proxy/" + childUUID + openSuffix + "?url=https%3A%2F%2Fexample.com", "parent /proxy/" + parentUUID + openSuffix},
		// other shell child traffic stays on the child
		{"/proxy/" + childUUID + "/preview/", "child /proxy/" + childUUID + "/preview/"},
		// parent's own open is untouched
		{"/proxy/" + parentUUID + openSuffix + "?url=x", "parent /proxy/" + parentUUID + openSuffix},
		// parent ended -> fall back to the child itself
		{"/proxy/open-orphan" + openSuffix + "?url=x", "orphan /proxy/open-orphan" + openSuffix},
	}
	for _, c := range cases {
		got = nil
		resp, err := http.Get(srv.URL + c.path)
		if err != nil {
			t.Fatalf("GET %s: %v", c.path, err)
		}
		resp.Body.Close()
		if len(got) != 1 || got[0] != c.want {
			t.Errorf("GET %s: served by %q, want %q", c.path, got, c.want)
		}
	}
}
