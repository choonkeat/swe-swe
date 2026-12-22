package main

// Tests for the portal-only additions to tunnelMux: string targets, streams
// opened from both ends, and per-stream flow control. The Agent View behaviour
// of the same mux is pinned by agentview_tunnel_mux_test.go, unmodified.

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newPortalMuxPair(t *testing.T, onOpenA, onOpenB func(*tunnelStream, string)) (a, b *tunnelMux) {
	t.Helper()
	ca, cb := newPipeMsgConnPair()
	a = newPortalMux(ca, true, onOpenA, nil)
	b = newPortalMux(cb, false, onOpenB, nil)
	go a.run()
	go b.run()
	t.Cleanup(func() {
		a.close()
		b.close()
	})
	return a, b
}

func shrinkPortalWindow(t *testing.T, n int) {
	t.Helper()
	old := portalStreamWindow
	portalStreamWindow = n
	t.Cleanup(func() { portalStreamWindow = old })
}

func recvStream(t *testing.T, ch <-chan *tunnelStream) *tunnelStream {
	t.Helper()
	select {
	case s := <-ch:
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("stream never arrived")
		return nil
	}
}

func TestPortalMuxOpenCarriesTarget(t *testing.T) {
	got := make(chan string, 1)
	a, _ := newPortalMuxPair(t, nil, func(s *tunnelStream, target string) { got <- target })
	if _, err := a.openTarget("box-1/session"); err != nil {
		t.Fatal(err)
	}
	select {
	case target := <-got:
		if target != "box-1/session" {
			t.Errorf("target = %q", target)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("open never arrived")
	}
}

// Both ends of a portal link open streams, so their ids must not collide.
func TestPortalMuxBothEndsOpenStreams(t *testing.T) {
	echo := func(prefix string) func(*tunnelStream, string) {
		return func(s *tunnelStream, _ string) {
			buf := make([]byte, 4)
			if _, err := io.ReadFull(s, buf); err != nil {
				return
			}
			s.Write([]byte(prefix + string(buf)))
			s.Close()
		}
	}
	a, b := newPortalMuxPair(t, echo("A:"), echo("B:"))
	sa, err := a.openTarget("x")
	if err != nil {
		t.Fatal(err)
	}
	sb, err := b.openTarget("y")
	if err != nil {
		t.Fatal(err)
	}
	if sa.id == sb.id {
		t.Fatalf("both ends allocated stream id %d", sa.id)
	}
	sa.Write([]byte("ping"))
	sb.Write([]byte("pong"))
	if got, err := io.ReadAll(sa); err != nil || string(got) != "B:ping" {
		t.Errorf("a's stream: %q, %v", got, err)
	}
	if got, err := io.ReadAll(sb); err != nil || string(got) != "A:pong" {
		t.Errorf("b's stream: %q, %v", got, err)
	}
}

// 64 MB through a reader slower than the sender: the sender waits, nothing is
// lost, and the receiver never holds more than one window.
func TestPortalMuxSlowReaderLosesNothing(t *testing.T) {
	shrinkPortalWindow(t, 256<<10)
	opened := make(chan *tunnelStream, 1)
	a, _ := newPortalMuxPair(t, nil, func(s *tunnelStream, _ string) { opened <- s })
	s, err := a.openTarget("bulk")
	if err != nil {
		t.Fatal(err)
	}
	r := recvStream(t, opened)

	const total = 64 << 20
	block := make([]byte, 1<<20)
	for i := range block {
		block[i] = byte(i * 31)
	}
	var written atomic.Int64
	wantSum := make(chan [32]byte, 1)
	go func() {
		h := sha256.New()
		for sent := 0; sent < total; sent += len(block) {
			block[0] = byte(sent >> 20)
			h.Write(block)
			if _, err := s.Write(block); err != nil {
				t.Errorf("write: %v", err)
				break
			}
			written.Add(int64(len(block)))
		}
		var sum [32]byte
		copy(sum[:], h.Sum(nil))
		wantSum <- sum
		s.Close()
	}()

	h := sha256.New()
	buf := make([]byte, 64<<10)
	n, reads := 0, 0
	for {
		k, err := r.Read(buf)
		h.Write(buf[:k])
		n += k
		if ahead := written.Load() - int64(n); ahead > int64(portalStreamWindow) {
			t.Fatalf("sender is %d bytes ahead of the reader, window is %d", ahead, portalStreamWindow)
		}
		if reads++; reads%64 == 0 {
			time.Sleep(time.Millisecond)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read after %d bytes: %v", n, err)
		}
	}
	if n != total {
		t.Fatalf("received %d bytes, want %d", n, total)
	}
	want := <-wantSum
	if !bytes.Equal(h.Sum(nil), want[:]) {
		t.Error("content changed in transit")
	}
}

func TestPortalMuxStalledStreamPausesSenderOnly(t *testing.T) {
	shrinkPortalWindow(t, 16<<10)
	stalled := make(chan *tunnelStream, 1)
	a, _ := newPortalMuxPair(t, nil, func(s *tunnelStream, target string) {
		if target == "stalled" {
			stalled <- s
			return
		}
		io.Copy(s, s)
		s.Close()
	})
	slow, err := a.openTarget("stalled")
	if err != nil {
		t.Fatal(err)
	}
	r := recvStream(t, stalled)
	payload := bytes.Repeat([]byte("0123456789abcdef"), 4<<10) // 64 KiB, 4 windows
	wrote := make(chan error, 1)
	go func() {
		_, err := slow.Write(payload)
		slow.Close()
		wrote <- err
	}()

	// Another stream keeps moving far more than one window.
	fast, err := a.openTarget("echo")
	if err != nil {
		t.Fatal(err)
	}
	go fast.Write(payload)
	got := make([]byte, len(payload))
	done := make(chan error, 1)
	go func() { _, err := io.ReadFull(fast, got); done <- err }()
	select {
	case err := <-done:
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("fast stream damaged: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stalled stream blocked another stream")
	}
	select {
	case err := <-wrote:
		t.Fatalf("write to a stalled reader finished early: %v", err)
	default:
	}

	// The reader wakes up: everything arrives.
	all, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(all, payload) {
		t.Fatalf("after the stall: %d of %d bytes, %v", len(all), len(payload), err)
	}
	if err := <-wrote; err != nil {
		t.Fatalf("paused write: %v", err)
	}
}

// A writer waiting for the reader must not hang when the stream or link dies.
func TestPortalMuxPausedWriterWakesOnClose(t *testing.T) {
	for name, kill := range map[string]func(local, peer *tunnelStream, m *tunnelMux){
		"local close": func(local, _ *tunnelStream, _ *tunnelMux) { local.Close() },
		"peer close":  func(_, peer *tunnelStream, _ *tunnelMux) { peer.Close() },
		"link lost":   func(_, _ *tunnelStream, m *tunnelMux) { m.close() },
	} {
		t.Run(name, func(t *testing.T) {
			shrinkPortalWindow(t, 4<<10)
			opened := make(chan *tunnelStream, 1)
			a, _ := newPortalMuxPair(t, nil, func(s *tunnelStream, _ string) { opened <- s })
			s, err := a.openTarget("x")
			if err != nil {
				t.Fatal(err)
			}
			peer := recvStream(t, opened)
			wrote := make(chan error, 1)
			go func() { _, err := s.Write(make([]byte, 64<<10)); wrote <- err }()
			time.Sleep(20 * time.Millisecond)
			kill(s, peer, a)
			select {
			case err := <-wrote:
				if err == nil {
					t.Error("write reported success although the stream died")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("writer still waiting after the stream died")
			}
		})
	}
}

// With nobody to serve it, a stream is refused instead of left open.
func TestPortalMuxRefusesStreamWithoutHandler(t *testing.T) {
	a, _ := newPortalMuxPair(t, nil, nil)
	s, err := a.openTarget("anything")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := s.Read(make([]byte, 1)); done <- err }()
	select {
	case err := <-done:
		if err != io.EOF {
			t.Errorf("read = %v, want EOF", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("unserved stream was left open")
	}
}

// recordingConn keeps every text frame, to pin what goes on the wire.
type recordingConn struct {
	tunnelMessageConn
	mu   sync.Mutex
	text []string
}

func (r *recordingConn) WriteMessage(mt int, data []byte) error {
	if mt == tunnelTextMessage {
		r.mu.Lock()
		r.text = append(r.text, string(data))
		r.mu.Unlock()
	}
	return nil
}

// Agent View's two ends can be different versions: its frames must not change.
func TestAgentViewMuxWireUnchanged(t *testing.T) {
	rec := &recordingConn{}
	m := newTunnelMux(rec, nil, nil)
	s, err := m.openStream(3000)
	if err != nil {
		t.Fatal(err)
	}
	s.enqueue(make([]byte, 3<<20))
	if _, err := io.ReadFull(s, make([]byte, 3<<20)); err != nil {
		t.Fatal(err)
	}
	if len(rec.text) != 1 || rec.text[0] != `{"op":"open","stream":1,"port":3000}` {
		t.Errorf("wire frames = %q", rec.text)
	}
	b, _ := json.Marshal(tunnelControl{Op: "close", Stream: 7})
	if string(b) != `{"op":"close","stream":7}` {
		t.Errorf("close frame = %s", b)
	}
}
