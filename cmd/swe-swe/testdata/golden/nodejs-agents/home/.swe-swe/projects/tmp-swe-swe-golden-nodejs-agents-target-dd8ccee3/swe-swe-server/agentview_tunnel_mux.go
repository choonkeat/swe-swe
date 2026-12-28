package main

// agentview_tunnel_mux.go -- stream multiplexer for the Agent View reverse
// tunnel. One WebSocket per session is dialed BY the swe-swe box to the
// browser backend (same trust direction as swe-swe-tunnel); every TCP
// connection the backend accepts on its own loopback becomes one stream over
// that WebSocket, and the swe-swe side replays it against 127.0.0.1:<port>.
//
// Wire protocol (fixed by tasks/2026-07-18-agent-view-reverse-tunnel.md):
//
//   - Control frames: WS text messages, JSON:
//     client -> backend  {"op":"sync","ports":[1977,3000]}      full desired set
//     backend -> client  {"op":"sync-result","bound":[...],"refused":[{"port":p,"reason":r}]}
//     backend -> client  {"op":"open","stream":7,"port":3000}   loopback accept
//     either direction   {"op":"close","stream":7}
//   - Data frames: WS binary messages, 4-byte big-endian stream id + payload.
//
// Team portal links (portal_link.go) reuse the mux through newPortalMux, which
// adds three things Agent View never sends:
//
//   - {"op":"open","stream":7,"target":"..."}: a named target, not a port.
//   - Both ends open streams: the dialer uses odd ids, the acceptor even ones.
//   - {"op":"grant","stream":7,"bytes":n}: flow control. A sender may be at
//     most one window ahead of the reader; reading earns it more.
//
// The mux is written against the tiny tunnelMessageConn interface (satisfied
// by *websocket.Conn) so unit tests drive it over net.Pipe-backed fakes.

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"sync"
	"time"
)

// Message type values match gorilla/websocket's TextMessage/BinaryMessage so a
// *websocket.Conn satisfies tunnelMessageConn without adaptation.
const (
	tunnelTextMessage   = 1
	tunnelBinaryMessage = 2
)

// tunnelMessageConn is the minimal message-oriented conn the mux runs over.
type tunnelMessageConn interface {
	ReadMessage() (messageType int, p []byte, err error)
	WriteMessage(messageType int, data []byte) error
	Close() error
}

// tunnelStreamBufMax bounds each stream's receive buffer. The WebSocket gives
// no per-stream flow control, so a consumer that stalls while its peer keeps
// sending would otherwise either grow memory without bound or head-of-line
// block every other stream behind the shared read loop. Policy: when a
// stream's buffered-but-unread bytes would exceed this bound, the mux kills
// THAT stream (close frame + local error) and keeps the others flowing. 4 MiB
// comfortably covers HTTP responses in flight between two loopback hops. Var,
// not const, so tests can shrink it.
var tunnelStreamBufMax = 4 << 20

type tunnelRefusal struct {
	Port   int    `json:"port"`
	Reason string `json:"reason"`
}

type tunnelControl struct {
	Op      string          `json:"op"`
	Ports   []int           `json:"ports,omitempty"`
	Bound   []int           `json:"bound,omitempty"`
	Refused []tunnelRefusal `json:"refused,omitempty"`
	Stream  uint32          `json:"stream,omitempty"`
	Port    int             `json:"port,omitempty"`

	// Portal links only.
	Target string `json:"target,omitempty"`
	Bytes  int    `json:"bytes,omitempty"`
	// Sessions is the "sessions" op: see portal_share.go.
	Sessions []portalSession `json:"sessions,omitempty"`
	// Recordings is the "recordings" op: see portal_recordings.go.
	Recordings []portalRecording `json:"recordings,omitempty"`
	// Name, on the "sessions" op, is the sender's current name: it can change
	// after the introduction. Absent from boxes that predate renaming.
	Name string `json:"name,omitempty"`
	// Boxes, from the host: whose sessions the list covers.
	Boxes []string `json:"boxes,omitempty"`
	// Names, from the host: every connected box's current name, by id.
	Names map[string]string `json:"names,omitempty"`
	// From, on "open" from the host, is the id of the box the stream comes
	// from: the host's own, or the one it passes the stream on for.
	From string `json:"from,omitempty"`
}

// portalStreamWindow is how far a portal stream's sender may run ahead of its
// reader. Both ends must agree on it, so changing it means a new
// portalProtocol number. Var, not const, so tests can shrink it.
var portalStreamWindow = 1 << 20

// portalChunkMax bounds one portal data frame, so a bulk stream lets other
// streams in between frames.
const portalChunkMax = 16 << 10

// encodeTunnelFrame prefixes payload with the 4-byte big-endian stream id.
func encodeTunnelFrame(stream uint32, payload []byte) []byte {
	b := make([]byte, 4+len(payload))
	binary.BigEndian.PutUint32(b, stream)
	copy(b[4:], payload)
	return b
}

// decodeTunnelFrame splits a data frame into stream id and payload.
func decodeTunnelFrame(b []byte) (uint32, []byte, error) {
	if len(b) < 4 {
		return 0, nil, fmt.Errorf("tunnel data frame too short: %d bytes", len(b))
	}
	return binary.BigEndian.Uint32(b), b[4:], nil
}

var (
	errTunnelStreamClosed = errors.New("tunnel: stream closed")
	errTunnelMuxClosed    = errors.New("tunnel: mux closed")
	errTunnelOverflow     = errors.New("tunnel: stream receive buffer overflow")
)

// tunnelMux multiplexes streams over one message conn. Symmetric, but in this
// protocol only the backend opens streams (on loopback accept) and only the
// client sends sync.
type tunnelMux struct {
	conn tunnelMessageConn

	writeMu sync.Mutex // serializes WriteMessage across streams + control

	mu      sync.Mutex
	streams map[uint32]*tunnelStream
	nextID  uint32
	idStep  uint32
	closed  bool

	// window > 0 turns on per-stream flow control (portal links only).
	window int
	pace   *linkPacer // set with window
	// onTarget replaces onOpen on portal links.
	onTarget func(s *tunnelStream, target string)
	// self, on the portal host, goes out as From on streams of its own.
	self string

	// onOpen runs in its own goroutine when the peer opens a stream (the
	// handler dials a local port and must not stall the read loop).
	onOpen func(s *tunnelStream, port int)
	// onControl runs synchronously in the read loop for sync / sync-result
	// ops so consecutive syncs are observed in order. Keep it quick.
	onControl func(tunnelControl)
}

func newTunnelMux(conn tunnelMessageConn, onOpen func(*tunnelStream, int), onControl func(tunnelControl)) *tunnelMux {
	return &tunnelMux{
		conn:      conn,
		streams:   make(map[uint32]*tunnelStream),
		idStep:    1,
		onOpen:    onOpen,
		onControl: onControl,
	}
}

// newPortalMux builds a mux for a team portal link. dialer is true on the end
// that dialed. A nil onTarget refuses every stream the peer opens.
func newPortalMux(conn tunnelMessageConn, dialer bool, onTarget func(*tunnelStream, string), onControl func(tunnelControl)) *tunnelMux {
	m := newTunnelMux(conn, nil, onControl)
	m.window = portalStreamWindow
	m.pace = newLinkPacer()
	m.idStep = 2
	if dialer {
		m.nextID = ^uint32(0) // first id wraps to 1; the acceptor's is 2
	}
	m.onTarget = onTarget
	if m.onTarget == nil {
		m.onTarget = func(s *tunnelStream, _ string) { s.Close() }
	}
	return m
}

// run is the read loop. It blocks until the conn dies or close() is called,
// then fails every remaining stream. Callers run it in a goroutine.
func (m *tunnelMux) run() error {
	defer m.failAll(errTunnelMuxClosed)
	for {
		mt, data, err := m.conn.ReadMessage()
		if err != nil {
			return err
		}
		switch mt {
		case tunnelTextMessage:
			var ctl tunnelControl
			if err := json.Unmarshal(data, &ctl); err != nil {
				log.Printf("tunnel: dropping unparseable control frame: %v", err)
				continue
			}
			m.handleControl(ctl)
		case tunnelBinaryMessage:
			id, payload, err := decodeTunnelFrame(data)
			if err != nil {
				log.Printf("tunnel: dropping bad data frame: %v", err)
				continue
			}
			m.deliver(id, payload)
			if m.pace != nil {
				m.arrived(len(payload)) // also for a stream that is gone
			}
		}
	}
}

func (m *tunnelMux) handleControl(ctl tunnelControl) {
	switch ctl.Op {
	case "open":
		s := newTunnelStream(ctl.Stream, ctl.Port, m)
		s.from = ctl.From
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return
		}
		if m.window > 0 && (m.streams[ctl.Stream] != nil || ctl.Stream%2 == m.nextID%2) {
			m.mu.Unlock()
			log.Printf("tunnel: ignoring open with stream id %d, which is not the peer's to use", ctl.Stream)
			return
		}
		m.streams[ctl.Stream] = s
		m.mu.Unlock()
		if m.onTarget != nil {
			go func() {
				defer recoverGoroutine("portal stream " + ctl.Target)
				m.onTarget(s, ctl.Target)
			}()
		} else if m.onOpen != nil {
			go m.onOpen(s, ctl.Port)
		}
	case "close":
		m.mu.Lock()
		s := m.streams[ctl.Stream]
		delete(m.streams, ctl.Stream)
		m.mu.Unlock()
		if s != nil {
			s.peerClosed()
		}
	case "grant":
		m.mu.Lock()
		s := m.streams[ctl.Stream]
		m.mu.Unlock()
		if s != nil && m.window > 0 {
			s.addCredit(ctl.Bytes)
		}
	case "ack":
		if m.pace != nil {
			m.pace.acked(ctl.Bytes, time.Now())
		}
	default:
		if m.onControl != nil {
			m.onControl(ctl)
		}
	}
}

// deliver appends a data frame to its stream's receive buffer. Data for an
// unknown (never-opened or already-closed) stream is dropped silently -- close
// races frames in flight, that is normal. Overflowing the bounded buffer
// kills the stream, never the mux.
func (m *tunnelMux) deliver(id uint32, payload []byte) {
	m.mu.Lock()
	s := m.streams[id]
	m.mu.Unlock()
	if s == nil {
		return
	}
	if !s.enqueue(payload) {
		log.Printf("tunnel: stream %d (port %d) exceeded %d byte buffer -- killing stream", id, s.port, s.bufMax())
		s.fail(errTunnelOverflow)
		m.closeStream(s, true)
	}
}

// openStream allocates a stream id, registers the stream, and tells the peer.
func (m *tunnelMux) openStream(port int) (*tunnelStream, error) {
	return m.open(tunnelControl{Port: port})
}

// openTarget opens a stream by name (portal links only).
func (m *tunnelMux) openTarget(target string) (*tunnelStream, error) {
	return m.open(tunnelControl{Target: target, From: m.self})
}

func (m *tunnelMux) open(ctl tunnelControl) (*tunnelStream, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, errTunnelMuxClosed
	}
	m.nextID += m.idStep
	id := m.nextID
	s := newTunnelStream(id, ctl.Port, m)
	m.streams[id] = s
	m.mu.Unlock()
	ctl.Op, ctl.Stream = "open", id
	if err := m.writeControl(ctl); err != nil {
		m.mu.Lock()
		delete(m.streams, id)
		m.mu.Unlock()
		return nil, err
	}
	return s, nil
}

func (m *tunnelMux) sendSync(ports []int) error {
	return m.writeControl(tunnelControl{Op: "sync", Ports: ports})
}

func (m *tunnelMux) sendSyncResult(bound []int, refused []tunnelRefusal) error {
	return m.writeControl(tunnelControl{Op: "sync-result", Bound: bound, Refused: refused})
}

func (m *tunnelMux) writeControl(ctl tunnelControl) error {
	b, err := json.Marshal(ctl)
	if err != nil {
		return err
	}
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	return m.conn.WriteMessage(tunnelTextMessage, b)
}

func (m *tunnelMux) writeData(s *tunnelStream, p []byte) error {
	ready := time.Now()
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	if m.pace != nil {
		m.pace.sent(s, len(p), ready)
	}
	return m.conn.WriteMessage(tunnelBinaryMessage, encodeTunnelFrame(s.id, p))
}

// closeStream unregisters s and (best effort) tells the peer. Idempotent.
func (m *tunnelMux) closeStream(s *tunnelStream, notifyPeer bool) {
	m.mu.Lock()
	_, registered := m.streams[s.id]
	delete(m.streams, s.id)
	m.mu.Unlock()
	if registered && notifyPeer {
		if err := m.writeControl(tunnelControl{Op: "close", Stream: s.id}); err != nil {
			log.Printf("tunnel: close frame for stream %d failed: %v", s.id, err)
		}
	}
}

// close tears down the conn; run() then unblocks and fails all streams.
func (m *tunnelMux) close() error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	return m.conn.Close()
}

// failAll marks every stream dead (used when the conn drops).
func (m *tunnelMux) failAll(err error) {
	m.mu.Lock()
	m.closed = true
	streams := make([]*tunnelStream, 0, len(m.streams))
	for _, s := range m.streams {
		streams = append(streams, s)
	}
	m.streams = make(map[uint32]*tunnelStream)
	m.mu.Unlock()
	for _, s := range streams {
		s.fail(err)
	}
}

// tunnelStream is one multiplexed byte stream. Read/Write/Close follow
// net.Conn-ish semantics: Read drains buffered data before reporting EOF,
// Write fails once either side closed, Close is idempotent.
type tunnelStream struct {
	id   uint32
	port int
	from string // tunnelControl.From of a stream the peer opened
	mux  *tunnelMux

	mu       sync.Mutex
	cond     *sync.Cond
	buf      []byte
	readErr  error // sticky: peer closed (io.EOF), overflow, mux dead
	writeErr error // sticky: local close or peer close

	// Flow control, unused when mux.window is 0.
	credit   int // bytes we may still send
	consumed int // bytes read since the last grant we sent
	onTheWay int // sent and not acknowledged; guarded by mux.pace.mu

	// Deadlines, for net/http on portal links; Agent View sets none.
	readBy, writeBy streamDeadline
}

// streamDeadline is one direction's deadline. Guarded by tunnelStream.mu.
type streamDeadline struct {
	at    time.Time
	timer *time.Timer
}

func (d *streamDeadline) passed() bool { return !d.at.IsZero() && !time.Now().Before(d.at) }

func (s *tunnelStream) setDeadline(d *streamDeadline, t time.Time) {
	defer s.wake() // after the unlock: the pacer's lock comes before s.mu
	s.mu.Lock()
	defer s.mu.Unlock()
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	d.at = t
	if !t.IsZero() {
		if wait := time.Until(t); wait > 0 {
			d.timer = time.AfterFunc(wait, s.wake)
		}
	}
}

// wake makes everything waiting on s look again.
func (s *tunnelStream) wake() {
	s.mu.Lock()
	s.cond.Broadcast()
	s.mu.Unlock()
	if s.mux.pace != nil {
		s.mux.pace.wake()
	}
}

// The deadlines follow net.Conn. A write already handed to the link is not
// interrupted, only one waiting for the reader.
func (s *tunnelStream) SetReadDeadline(t time.Time) error  { s.setDeadline(&s.readBy, t); return nil }
func (s *tunnelStream) SetWriteDeadline(t time.Time) error { s.setDeadline(&s.writeBy, t); return nil }
func (s *tunnelStream) SetDeadline(t time.Time) error {
	s.SetReadDeadline(t)
	return s.SetWriteDeadline(t)
}

func newTunnelStream(id uint32, port int, m *tunnelMux) *tunnelStream {
	s := &tunnelStream{id: id, port: port, mux: m, credit: m.window}
	s.cond = sync.NewCond(&s.mu)
	return s
}

// bufMax is the most unread data a stream may hold. With flow control a
// well-behaved peer can never exceed the window.
func (s *tunnelStream) bufMax() int {
	if s.mux.window > 0 {
		return s.mux.window
	}
	return tunnelStreamBufMax
}

func (s *tunnelStream) addCredit(n int) {
	if n <= 0 {
		return
	}
	s.mu.Lock()
	// More than one window can never be owed.
	s.credit = min(s.credit+min(n, s.mux.window), s.mux.window)
	s.cond.Broadcast()
	s.mu.Unlock()
}

// enqueue appends received data; false means the bounded buffer would
// overflow and the caller must kill the stream.
func (s *tunnelStream) enqueue(p []byte) bool {
	if len(p) == 0 {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return true // stream already dead; drop quietly
	}
	if len(s.buf)+len(p) > s.bufMax() {
		return false
	}
	s.buf = append(s.buf, p...)
	s.cond.Broadcast()
	return true
}

func (s *tunnelStream) Read(p []byte) (int, error) {
	n, grant, err := s.read(p)
	if grant > 0 {
		// Outside s.mu: a write can block on the network. A failure means the
		// link is dying, which the next Read reports.
		if gerr := s.mux.writeControl(tunnelControl{Op: "grant", Stream: s.id, Bytes: grant}); gerr != nil {
			log.Printf("tunnel: grant for stream %d failed: %v", s.id, gerr)
		}
	}
	return n, err
}

// read drains the buffer and says how many bytes to grant the sender (0 = no
// grant due). Grants go out once half a window was read, not on every Read.
func (s *tunnelStream) read(p []byte) (n, grant int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.buf) == 0 && s.readErr == nil && !s.readBy.passed() {
		s.cond.Wait()
	}
	if s.readBy.passed() {
		return 0, 0, os.ErrDeadlineExceeded
	}
	if len(s.buf) == 0 {
		return 0, 0, s.readErr
	}
	n = copy(p, s.buf)
	s.buf = s.buf[n:]
	if s.mux.window > 0 && s.readErr == nil {
		s.consumed += n
		if s.consumed >= s.mux.window/2 {
			grant, s.consumed = s.consumed, 0
		}
	}
	return n, grant, nil
}

func (s *tunnelStream) Write(p []byte) (int, error) {
	if s.mux.window > 0 {
		return s.writeWithCredit(p)
	}
	s.mu.Lock()
	err := s.writeErr
	s.mu.Unlock()
	if err != nil {
		return 0, err
	}
	if err := s.mux.writeData(s, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// writeWithCredit sends p in chunks, waiting whenever the reader is a full
// window behind.
func (s *tunnelStream) writeWithCredit(p []byte) (int, error) {
	sent := 0
	for sent < len(p) {
		s.mu.Lock()
		for s.credit == 0 && s.writeErr == nil && !s.writeBy.passed() {
			s.cond.Wait()
		}
		if s.writeErr == nil && s.writeBy.passed() {
			s.mu.Unlock()
			return sent, os.ErrDeadlineExceeded
		}
		if s.writeErr != nil {
			err := s.writeErr
			s.mu.Unlock()
			return sent, err
		}
		n := min(len(p)-sent, s.credit, portalChunkMax)
		s.credit -= n
		s.mu.Unlock()
		if err := s.mux.pace.reserve(s, n); err != nil {
			s.addCredit(n) // not sent; the stream may outlive a deadline
			return sent, err
		}
		if err := s.mux.writeData(s, p[sent:sent+n]); err != nil {
			return sent, err
		}
		sent += n
	}
	return sent, nil
}

// Close ends the stream locally and notifies the peer. Idempotent.
func (s *tunnelStream) Close() error {
	s.mu.Lock()
	alreadyDead := s.writeErr != nil && s.readErr != nil
	if s.writeErr == nil {
		s.writeErr = errTunnelStreamClosed
	}
	if s.readErr == nil {
		s.readErr = errTunnelStreamClosed
	}
	s.mu.Unlock()
	s.wake()
	if !alreadyDead {
		s.mux.closeStream(s, true)
	}
	return nil
}

// peerClosed handles the peer's close frame: buffered data stays readable,
// then Read reports io.EOF; writes fail immediately.
func (s *tunnelStream) peerClosed() {
	s.mu.Lock()
	if s.readErr == nil {
		s.readErr = io.EOF
	}
	if s.writeErr == nil {
		s.writeErr = errTunnelStreamClosed
	}
	s.mu.Unlock()
	s.wake()
}

// fail marks the stream dead with err (overflow, mux teardown). Pending and
// future reads see err once the buffer would block; writes fail.
func (s *tunnelStream) fail(err error) {
	s.mu.Lock()
	if s.readErr == nil {
		s.readErr = err
	}
	if s.writeErr == nil {
		s.writeErr = err
	}
	s.mu.Unlock()
	s.wake()
}
