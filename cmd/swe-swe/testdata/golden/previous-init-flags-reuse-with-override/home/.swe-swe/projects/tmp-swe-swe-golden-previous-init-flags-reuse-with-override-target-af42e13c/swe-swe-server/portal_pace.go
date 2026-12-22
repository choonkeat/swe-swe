package main

// portal_pace.go -- keeps a portal link responsive. Everything on a link is
// sent in order, so bytes queued in front of a slow connection hold up all
// that follows: with two downloads running, a typed key took seconds. The
// sender therefore keeps few bytes on the way, only as many as the connection
// carries without a noticeable queue.
//
// The receiver acknowledges bytes as they arrive (op "ack"). The time that
// takes, against the shortest seen lately, is the queue.

import (
	"log"
	"os"
	"sync"
	"time"
)

const (
	paceMinLimit   = 32 << 10
	paceStartLimit = 128 << 10
	paceMaxLimit   = 8 << 20
	// How much queueing is accepted. Less would leave a fast link idle
	// whenever its delay varies.
	paceQueue = 100 * time.Millisecond
	// The shortest time is forgotten after one to two of these, as the route
	// may change.
	paceMemory = 30 * time.Second
)

type pacedFrame struct {
	s     *tunnelStream
	bytes int
	at    time.Time
}

type linkPacer struct {
	mu   sync.Mutex
	cond *sync.Cond

	frames   []pacedFrame // not acknowledged, in the order sent
	onTheWay int
	limit    int
	steady   bool // the first queue was seen; grow more carefully

	shortest, shortestNext time.Duration
	remembered             time.Time
	lastCut                time.Time

	// The receiving side: bytes to acknowledge. A goroutine of its own sends
	// them, as the read loop must never wait for a write.
	owed   int
	acking bool
}

func newLinkPacer() *linkPacer {
	p := &linkPacer{limit: paceStartLimit}
	p.cond = sync.NewCond(&p.mu)
	return p
}

// reserve waits until n more bytes of s may be sent. A stream with nothing on
// the way never waits: that is what lets typing pass downloads.
func (p *linkPacer) reserve(s *tunnelStream, n int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for p.onTheWay+n > p.limit && s.onTheWay > 0 {
		if err := s.writeState(); err != nil {
			return err
		}
		p.cond.Wait()
	}
	p.onTheWay += n
	s.onTheWay += n
	return nil
}

// sent records a frame. The caller holds the mux's writeMu, so the order is
// the one on the wire. at is when the frame was ready.
func (p *linkPacer) sent(s *tunnelStream, n int, at time.Time) {
	p.mu.Lock()
	p.frames = append(p.frames, pacedFrame{s, n, at})
	p.mu.Unlock()
}

// acked takes n bytes off the wire, oldest first, and adjusts the limit.
func (p *linkPacer) acked(n int, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	full := p.onTheWay+portalChunkMax > p.limit
	var took time.Duration
	got := 0
	for n > 0 && len(p.frames) > 0 {
		f := &p.frames[0]
		k := min(n, f.bytes)
		n, f.bytes, got = n-k, f.bytes-k, got+k
		f.s.onTheWay -= k
		p.onTheWay -= k
		if f.bytes == 0 {
			took = now.Sub(f.at)
			p.frames = p.frames[1:]
		}
	}
	if took > 0 {
		p.adjust(took, got, full, now)
	}
	p.cond.Broadcast()
}

func (p *linkPacer) adjust(took time.Duration, got int, full bool, now time.Time) {
	if now.Sub(p.remembered) > paceMemory {
		p.shortest, p.shortestNext, p.remembered = p.shortestNext, 0, now
	}
	if p.shortest == 0 || took < p.shortest {
		p.shortest = took
	}
	if p.shortestNext == 0 || took < p.shortestNext {
		p.shortestNext = took
	}
	switch {
	case took > p.shortest+paceQueue:
		p.steady = true
		if now.Sub(p.lastCut) > took { // once per round: older frames repeat it
			p.lastCut = now
			fit := float64(p.shortest+paceQueue/2) / float64(took)
			p.limit = max(paceMinLimit, int(float64(p.limit)*max(0.5, fit)))
		}
	case !full:
	case p.steady:
		// The shorter the queue, the faster.
		p.limit += int(int64(got) * int64(p.shortest+paceQueue-took) / int64(2*paceQueue))
	default:
		p.limit += got
	}
	p.limit = min(p.limit, paceMaxLimit)
}

// wake makes writers look at their stream again.
func (p *linkPacer) wake() {
	p.mu.Lock()
	p.cond.Broadcast()
	p.mu.Unlock()
}

// arrived notes n bytes to acknowledge. Those that come while an
// acknowledgement is being sent go into the next.
func (m *tunnelMux) arrived(n int) {
	p := m.pace
	p.mu.Lock()
	defer p.mu.Unlock()
	p.owed += n
	if p.acking || p.owed == 0 {
		return
	}
	p.acking = true
	go func() {
		defer recoverGoroutine("team portal acknowledgements")
		for {
			p.mu.Lock()
			n := p.owed
			p.owed = 0
			p.acking = n > 0
			p.mu.Unlock()
			if n == 0 {
				return
			}
			if err := m.writeControl(tunnelControl{Op: "ack", Bytes: n}); err != nil {
				log.Printf("tunnel: acknowledging failed: %v", err)
				return // the link is dead; acking stays set
			}
		}
	}()
}

// writeState is nil while s can be written to.
func (s *tunnelStream) writeState() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writeErr == nil && s.writeBy.passed() {
		return os.ErrDeadlineExceeded
	}
	return s.writeErr
}
