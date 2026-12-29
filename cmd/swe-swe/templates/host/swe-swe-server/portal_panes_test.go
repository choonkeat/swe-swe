package main

// Preview, Files and Agent View of a teammate's session, in both address
// forms and with either box in single-port mode.

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// fakePaneApp listens where one of a session's panes would.
func fakePaneApp(t *testing.T, name string, port int) {
	t.Helper()
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprintf(w, "%s path=%s raw=%s host=%s origin=%s cookies=%s", name, r.URL.Path, r.URL.RawPath, r.Host, r.Header.Get("Origin"), r.Header.Get("Cookie"))
	})
	mux.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, `<html><head></head><body><a href="/abs">x</a></body></html>`)
	})
	mux.HandleFunc("/go", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "app", Value: "1", Domain: "lvh.me"})
		w.Header().Set("Location", fmt.Sprintf("http://localhost:%d/landed", port))
		w.WriteHeader(http.StatusFound)
	})
	big := bytes.Repeat([]byte("0123456789abcdef"), 1<<20) // 16 MiB
	mux.HandleFunc("/big", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(big))
	})
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		c, err := (&websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			mt, b, err := c.ReadMessage()
			if err != nil {
				return
			}
			c.WriteMessage(mt, append([]byte(name+" "), b...))
		}
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
}

func TestPortalJoinedPanes(t *testing.T) {
	for _, ownerSingle := range []bool{false, true} {
		for _, guestSingle := range []bool{false, true} {
			t.Run(fmt.Sprintf("owner single=%v guest single=%v", ownerSingle, guestSingle), func(t *testing.T) {
				testJoinedPanes(t, ownerSingle, guestSingle)
			})
		}
	}
}

func testJoinedPanes(t *testing.T, ownerSingle, guestSingle bool) {
	saved := singlePortMode
	t.Cleanup(func() { singlePortMode = saved })
	singlePortMode = ownerSingle
	rig := newJoinRig(t)
	id := rig.sess.UUID
	fakePaneApp(t, "preview", rig.sess.PreviewPort)
	fakePaneApp(t, "files", rig.sess.FilesPort)
	fakePaneApp(t, "vnc", rig.sess.VNCPort)
	singlePortMode = guestSingle
	rig.open(t)
	if rig.guest.status().SinglePort != guestSingle {
		t.Error("Settings cannot tell how many addresses there are")
	}

	ws, _, err := rig.dial(t, "/ws/"+id+"?assistant=fake&team=1")
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	until(t, ws, "status", message("status", &st))
	slot := previewPortStart + 1
	ports := map[string]int{"preview": previewProxyPort(slot), "files": filesProxyPort(filesPortFromPreview(slot)), "vnc": vncProxyPort(vncPortFromPreview(slot))}
	for pane, port := range ports {
		got := st[pane+"ProxyPort"]
		if guestSingle && got != nil || !guestSingle && got != float64(port) {
			t.Errorf("%sProxyPort = %v (our port would be %d)", pane, got, port)
		}
	}
	if st["filesPort"] != float64(rig.sess.FilesPort) || st["previewPort"] != float64(rig.sess.PreviewPort) || st["previewVhostSuffix"] != "lvh.me" {
		t.Errorf("status: %v", st)
	}

	for pane, port := range ports {
		check := func(base string, portForm bool) {
			t.Helper()
			code, body, hdr := rig.get(t, base+"/sub%2Fdir/x?q=1")
			if code != 200 || !strings.HasPrefix(body, pane+" ") || !strings.Contains(body, "path=/sub/dir/x") && !strings.Contains(body, "path=/sub%2Fdir/x") ||
				(!strings.Contains(body, "host=localhost:") && !(pane == "files" && portForm)) || strings.Contains(body, authCookieName) || !strings.Contains(body, "mine=yes") {
				t.Fatalf("%s: %d %s", base, code, body)
			}
			if sandboxed := strings.HasPrefix(hdr.Get("Content-Security-Policy"), "sandbox;"); sandboxed == portForm {
				t.Errorf("%s: headers %v", base, hdr)
			}
			// Our /__probe__ is answered here, without the owner.
			if code, _, hdr := rig.get(t, base+"/__probe__"); portForm && (code != 200 || hdr.Get("X-Agent-Reverse-Proxy") != "1") {
				t.Errorf("%s: probe %d %v", base, code, hdr)
			}
			// Agent View only ever loads its own page and socket.
			if pane != "vnc" && portForm {
				u, _ := url.Parse(base)
				if code, _, hdr := rig.get(t, base+"/go"); code != 302 || hdr.Get("Location") != base+"/landed" && !(pane == "files" && portForm) {
					t.Errorf("%s: redirect %d to %q (we are %s)", base, code, hdr.Get("Location"), u.Host)
				}
			}
			if code, body, _ := rig.get(t, base+"/page"); code != 200 || pane != "vnc" && !strings.Contains(body, "/abs") {
				t.Errorf("%s: page %d %.300s", base, code, body)
			}
			c, _, err := rig.dial(t, "ws"+strings.TrimPrefix(base, "http")+"/ws")
			if err != nil {
				t.Fatalf("%s: WebSocket: %v", base, err)
			}
			send, want := "hi", "hi"
			if pane == "vnc" { // a key press, then a request for the picture
				hello, ask := "RFB 003.008\n\x01\x01", "\x03\x01\x00\x00\x00\x00\x00\x10\x00\x10"
				send, want = hello+"\x04\x01\x00\x00\x00\x00\x00a"+ask, hello+ask
			}
			c.WriteMessage(websocket.BinaryMessage, []byte(send))
			until(t, c, "echo", func(_ int, b []byte) bool { return string(b) == pane+" "+want })
			if pane != "preview" { // saving a file has tests of its own
				resp, err := rig.client.Post(base+"/a.md", "text/plain", strings.NewReader("x"))
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if resp.StatusCode != http.StatusNotFound {
					t.Errorf("%s: a guest's POST got through: %d", base, resp.StatusCode)
				}
			}
			req, _ := http.NewRequest("GET", base+"/big", nil)
			req.Header.Set("Range", "bytes=16-31")
			resp, err := rig.client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusPartialContent || string(b) != "0123456789abcdef" {
				t.Errorf("%s: range %d %q", base, resp.StatusCode, b)
			}
			if code, body, _ := rig.get(t, base+"/big"); code != 200 || len(body) != 16<<20 {
				t.Errorf("%s: big download %d, %d bytes", base, code, len(body))
			}
		}
		check(rig.guestSrv.URL+"/proxy/"+id+"/"+pane, false)
		if guestSingle {
			if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second); err == nil {
				c.Close()
				t.Errorf("%s: a port was opened in single-port mode", pane)
			}
			continue
		}
		base := fmt.Sprintf("http://127.0.0.1:%d", port)
		check(base, true)
		if resp, err := http.Get(base + "/"); err != nil || resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s port without a login: %v %v", pane, resp, err)
		}
	}
	for _, what := range []string{"vnc", "files", "preview"} {
		if code, body, _ := rig.get(t, "/api/session/"+id+"/"+what+"-ready"); what != "vnc" && code != 200 {
			t.Errorf("%s-ready: %d %s", what, code, body)
		}
	}

	resp, err := rig.client.Post(rig.guestSrv.URL+"/api/session/"+id+"/leave", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	for pane, port := range ports {
		if ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port)); err != nil {
			t.Errorf("%s port still taken after Leave: %v", pane, err)
		} else {
			ln.Close()
		}
	}
}

// Preview subdomains: the owner's box picks the app by the address the browser
// used here.
func TestPortalJoinedPreviewSubdomains(t *testing.T) {
	t.Setenv("SWE_PREVIEW_REACH_DOMAIN", "box.example")
	rig := newJoinRig(t)
	rig.sess.PreviewReachLabel = "" // the owner's box has no such setting
	fakePaneApp(t, "main", rig.sess.PreviewPort)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	other := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	fakePaneApp(t, "other", other)
	rig.open(t)
	port := previewProxyPort(previewPortStart + 1)
	ask := func(path, host string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
		req.Host = fmt.Sprintf("%s:%d", host, port)
		req.Header.Set("Origin", "http://"+req.Host)
		req.Header.Set(portalBrowserHostHeader, "other-"+fmt.Sprint(other)+".evil") // ours to set, not the browser's
		resp, err := rig.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, string(b)
	}
	for _, c := range []struct{ host, want string }{
		{"localhost", fmt.Sprintf("main path=/ raw= host=localhost:%d ", rig.sess.PreviewPort)},
		{"box.example", fmt.Sprintf("main path=/ raw= host=localhost:%d ", rig.sess.PreviewPort)},                        // our own name is not an app's
		{fmt.Sprintf("%d.team.example", port), fmt.Sprintf("main path=/ raw= host=localhost:%d ", rig.sess.PreviewPort)}, // {port}.{hostname}
		{"app1.box.example", fmt.Sprintf("main path=/ raw= host=app1.lvh.me:%d ", rig.sess.PreviewPort)},
		{fmt.Sprintf("app1-%d.box.example", rig.sess.PreviewPort), fmt.Sprintf("main path=/ raw= host=app1.lvh.me:%d ", rig.sess.PreviewPort)},
	} {
		_, body := ask("/", c.host)
		if !strings.HasPrefix(body, c.want) || !strings.Contains(body, fmt.Sprintf("origin=http://%s:%d ", c.host, port)) {
			t.Errorf("%s: %q, want %q", c.host, body, c.want)
		}
		resp, _ := ask("/go", c.host)
		if want := fmt.Sprintf("http://%s:%d/landed", c.host, port); strings.HasPrefix(c.want, "main") && resp.Header.Get("Location") != want && !strings.Contains(c.host, "app1") {
			t.Errorf("%s: redirect to %q, want %q", c.host, resp.Header.Get("Location"), want)
		}
		if set := resp.Header.Get("Set-Cookie"); strings.HasPrefix(c.host, "app") && !strings.Contains(set, "Domain=box.example") {
			t.Errorf("%s: %q", c.host, set)
		}
	}
	// Whatever else listens on the owner's box is not for guests.
	for _, host := range []string{fmt.Sprintf("app2-%d.box.example", other), fmt.Sprintf("%d.box.example", other)} {
		if resp, body := ask("/", host); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d %s", host, resp.StatusCode, body)
		}
	}
	// Pinned mode, without wildcard names: the user picks the app.
	resp, err := rig.client.Post(fmt.Sprintf("http://127.0.0.1:%d%s", port, previewVhostPinPath), "application/json",
		strings.NewReader(fmt.Sprintf(`{"name":"app3","port":%d}`, other)))
	if err != nil || resp.StatusCode != http.StatusNotFound || rig.sess.getVhostPin() != nil {
		t.Fatalf("a guest picked the app: %v %v", resp, err)
	}
	rig.sess.setVhostPin("app3", other)
	if _, body := ask("/", "localhost"); !strings.HasPrefix(body, "other ") || !strings.Contains(body, "host=app3.lvh.me:") {
		t.Errorf("pinned: %s", body)
	}
}
