package main

// The portal over a slow connection.

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// slowLink forwards to target with a one-way delay and a limit on bytes per
// second, each way, and returns its own address.
func slowLink(t *testing.T, target string, delay time.Duration, perSecond int) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	type chunk struct {
		b   []byte
		due time.Time
	}
	carry := func(dst, src net.Conn) {
		line := make(chan chunk, 1024)
		go func() {
			defer dst.Close()
			for c := range line {
				time.Sleep(time.Until(c.due))
				if _, err := dst.Write(c.b); err != nil {
					src.Close()
				}
			}
		}()
		defer close(line)
		free := time.Now() // when the wire has sent what it was given
		for {
			b := make([]byte, 4096)
			n, err := src.Read(b)
			if err != nil {
				return
			}
			if now := time.Now(); free.Before(now) {
				free = now
			}
			free = free.Add(time.Duration(n) * time.Second / time.Duration(perSecond))
			if ahead := time.Until(free); ahead > 5*time.Millisecond { // short sleeps are too coarse
				time.Sleep(ahead)
			}
			line <- chunk{b[:n], free.Add(delay)}
		}
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			up, err := net.Dial("tcp", target)
			if err != nil {
				c.Close()
				continue
			}
			go carry(up, c)
			go carry(c, up)
		}
	}()
	return "http://" + ln.Addr().String()
}

// Typing stays usable while files download over the same slow connection.
func TestPortalTypingDuringDownloadOnSlowLink(t *testing.T) {
	rig := newJoinRig(t)
	fakePaneApp(t, "files", filesPortFromPreview(rig.sess.PreviewPort))
	_, key, err := parsePortalJoinLink(rig.host.status().JoinLink)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(rig.host.state.Address)
	// A 2 Mbit/s upload with 100 ms there and back, as from a home.
	const perSecond, rtt = 250_000, 100 * time.Millisecond
	joinTestPortal(t, rig.owner, portalJoinLink(slowLink(t, u.Host, rtt/2, perSecond), key), "Ann")
	rig.share(t)
	rig.open(t)

	base := rig.guestSrv.URL + "/proxy/" + rig.sess.UUID
	ws, _, err := rig.dial(t, "/ws/"+rig.sess.UUID+"?assistant=fake&team=1")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	typed := func() time.Duration {
		n++
		mark, start := fmt.Sprintf("mark%dx", n), time.Now()
		ws.WriteMessage(websocket.BinaryMessage, []byte(mark))
		var out bytes.Buffer
		until(t, ws, mark, func(_ int, b []byte) bool { out.Write(b); return bytes.Contains(out.Bytes(), []byte(mark)) })
		return time.Since(start)
	}
	quiet := typed()

	got := make(chan int, 2)
	for i := 0; i < 2; i++ {
		resp, err := rig.client.Get(base + "/files/big")
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("download: %v %v", resp, err)
		}
		defer resp.Body.Close()
		go func() { n, _ := io.CopyN(io.Discard, resp.Body, 1<<18); got <- int(n) }()
	}
	time.Sleep(1500 * time.Millisecond) // let the download fill the wire
	var worst time.Duration
	for i := 0; i < 8; i++ {
		worst = max(worst, typed())
		time.Sleep(100 * time.Millisecond)
	}
	start := time.Now()
	if a := <-got; a != 1<<18 {
		t.Errorf("the download stopped after %d bytes", a)
	}
	t.Logf("typing: %s when quiet, at worst %s during 2 downloads; downloads went on for %s", quiet, worst, time.Since(start))
	if worst > time.Second {
		t.Errorf("a key takes %s to show up during a download", worst)
	}
}

func TestLinkPacer(t *testing.T) {
	p := newLinkPacer()
	bulk, keys := &tunnelStream{}, &tunnelStream{}
	bulk.cond, keys.cond = sync.NewCond(&bulk.mu), sync.NewCond(&keys.mu)
	now := time.Unix(1000, 0)
	// round fills the wire and acknowledges it all after took.
	round := func(took time.Duration) {
		sent := now
		for p.onTheWay+portalChunkMax <= p.limit {
			if err := p.reserve(bulk, portalChunkMax); err != nil {
				t.Fatal(err)
			}
			p.sent(bulk, portalChunkMax, sent)
		}
		now = now.Add(took)
		p.acked(p.onTheWay, now)
	}
	for i := 0; i < 5; i++ {
		round(20 * time.Millisecond)
	}
	fast := p.limit
	if fast < 1<<20 {
		t.Errorf("limit is %d after 5 rounds without a queue", fast)
	}
	for i := 0; i < 20; i++ {
		round(500 * time.Millisecond)
	}
	if p.limit != paceMinLimit {
		t.Errorf("limit is %d with a long queue", p.limit)
	}
	round(20 * time.Millisecond)
	if p.limit <= paceMinLimit || p.limit > 2*paceMinLimit {
		t.Errorf("limit is %d one round after the queue went", p.limit)
	}

	// With the wire full, a bulk stream waits and another does not.
	for p.onTheWay+portalChunkMax <= p.limit {
		p.reserve(bulk, portalChunkMax)
	}
	if err := p.reserve(keys, 10); err != nil {
		t.Fatal(err)
	}
	blocked := make(chan error, 1)
	go func() { blocked <- p.reserve(bulk, portalChunkMax) }()
	select {
	case <-blocked:
		t.Fatal("sent more than the limit")
	case <-time.After(20 * time.Millisecond):
	}
	bulk.mu.Lock()
	bulk.writeErr = errTunnelStreamClosed
	bulk.mu.Unlock()
	p.wake()
	if err := <-blocked; err != errTunnelStreamClosed {
		t.Errorf("waiting on a closed stream: %v", err)
	}
	// Acknowledging more than was sent does no harm.
	p.acked(1<<30, now)
	if p.onTheWay < 0 {
		t.Errorf("%d bytes on the way", p.onTheWay)
	}
}
