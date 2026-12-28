package main

// portal_guest_vnc.go -- Agent View for a guest: they see the browser and
// cannot touch it.
//
// The viewer page can be told to be view only, but that is the guest's own page
// to change. So what it sends is read here, message by message, and only what
// drawing needs goes on (RFC 6143, and the extensions noVNC uses). It works in
// front of a remote browser backend too.

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httputil"
	"time"

	"github.com/gorilla/websocket"
)

// viewOnlyForGuests serves a guest's VNC connection filtered, and everything
// else as proxy does.
func viewOnlyForGuests(proxy http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Any upgrade, however it is spelled: the relay takes only a WebSocket.
		if isGuest(r.Context()) && len(r.Header["Upgrade"]) > 0 {
			relayViewOnly(w, r, proxy)
			return
		}
		proxy.ServeHTTP(w, r)
	})
}

func relayViewOnly(w http.ResponseWriter, r *http.Request, proxy http.Handler) {
	rp, ok := proxy.(*httputil.ReverseProxy)
	if !ok || rp.Director == nil {
		http.Error(w, "Agent View is not available", http.StatusBadGateway)
		return
	}
	out := r.Clone(r.Context())
	rp.Director(out)
	out.URL.Scheme = "ws"
	protocols := websocket.Subprotocols(r)
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second, Subprotocols: protocols}
	vnc, _, err := dialer.DialContext(r.Context(), out.URL.String(), nil)
	if err != nil {
		log.Printf("Agent View for a guest: %v", err)
		http.Error(w, "Bad Gateway", http.StatusBadGateway)
		return
	}
	defer vnc.Close()
	var hdr http.Header
	if p := vnc.Subprotocol(); p != "" {
		hdr = http.Header{"Sec-Websocket-Protocol": {p}}
	}
	guest, err := upgrader.Upgrade(w, r, hdr)
	if err != nil {
		log.Printf("Agent View for a guest: %v", err)
		return
	}
	defer guest.Close()

	ended := make(chan struct{}, 2)
	go func() {
		defer recoverGoroutine("Agent View to a guest")
		defer func() { ended <- struct{}{} }()
		for {
			mt, b, err := vnc.ReadMessage()
			if err != nil || guest.WriteMessage(mt, b) != nil {
				return
			}
		}
	}()
	go func() {
		defer recoverGoroutine("Agent View from a guest")
		defer func() { ended <- struct{}{} }()
		var f rfbViewOnly
		for {
			_, b, err := guest.ReadMessage()
			if err != nil {
				return
			}
			b, err = f.filter(b)
			if len(b) > 0 && vnc.WriteMessage(websocket.BinaryMessage, b) != nil {
				return
			}
			if err != nil {
				log.Printf("Agent View for a guest: closed: %v", err)
				return
			}
		}
	}()
	<-ended
}

// rfbViewOnly reads what a VNC client sends, cut into pieces anywhere, and
// keeps what a viewer needs. The zero value is a new connection.
type rfbViewOnly struct {
	step rfbStep
	buf  []byte // the start of a message that is not complete yet
	skip uint32 // bytes of a dropped message still to come
}

type rfbStep int

const (
	rfbVersion rfbStep = iota
	rfbSecurity
	rfbPassword
	rfbInit
	rfbMessages
)

// errNeedMore: the message goes on in a later piece.
var errNeedMore = errors.New("incomplete")

func (f *rfbViewOnly) filter(in []byte) (out []byte, err error) {
	f.buf = append(f.buf, in...)
	for {
		if n := min(uint32(len(f.buf)), f.skip); n > 0 {
			f.buf, f.skip = f.buf[n:], f.skip-n
		}
		if len(f.buf) == 0 {
			f.buf = nil
			return out, nil
		}
		msg, err := f.next()
		if err == errNeedMore {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		out = append(out, msg...)
	}
}

// next takes one message off buf and returns what to pass on of it.
func (f *rfbViewOnly) next() ([]byte, error) {
	b := f.buf
	take := func(n int) ([]byte, error) {
		if len(b) < n {
			return nil, errNeedMore
		}
		f.buf = b[n:]
		return b[:n:n], nil
	}
	drop := func(n uint32) ([]byte, error) {
		f.skip = n
		return nil, nil
	}

	switch f.step {
	case rfbVersion:
		msg, err := take(12)
		if err != nil {
			return nil, err
		}
		// Before 3.7 the server picks the security type, so what follows
		// could not be told from here.
		if v := string(msg); v != "RFB 003.007\n" && v != "RFB 003.008\n" {
			return nil, fmt.Errorf("unknown version %q", v)
		}
		f.step = rfbSecurity
		return msg, nil
	case rfbSecurity:
		switch b[0] {
		case 1: // none
			f.step = rfbInit
		case 2: // password
			f.step = rfbPassword
		default:
			return nil, fmt.Errorf("unknown security type %d", b[0])
		}
		return take(1)
	case rfbPassword:
		msg, err := take(16)
		if err == nil {
			f.step = rfbInit
		}
		return msg, err
	case rfbInit:
		f.step = rfbMessages
		if _, err := take(1); err != nil {
			return nil, err
		}
		return []byte{1}, nil // shared; 0 would close everybody else's view
	}

	switch b[0] {
	case 0: // SetPixelFormat
		return take(20)
	case 2: // SetEncodings
		if len(b) < 4 {
			return nil, errNeedMore
		}
		return take(4 + 4*int(binary.BigEndian.Uint16(b[2:])))
	case 3: // FramebufferUpdateRequest
		return take(10)
	case 150: // EnableContinuousUpdates
		return take(10)
	case 248: // Fence: answers to the server's
		if len(b) < 9 {
			return nil, errNeedMore
		}
		if b[8] > 64 {
			return nil, fmt.Errorf("fence of %d bytes", b[8])
		}
		return take(9 + int(b[8]))

	case 4: // KeyEvent
		return drop(8)
	case 5: // PointerEvent
		return drop(6)
	case 6: // ClientCutText; a negative length is the extended clipboard
		if len(b) < 8 {
			return nil, errNeedMore
		}
		n := int32(binary.BigEndian.Uint32(b[4:]))
		if n < 0 {
			n = -n
		}
		if n < 0 || n > 1<<30 {
			return nil, fmt.Errorf("clipboard of %d bytes", uint32(n))
		}
		return drop(8 + uint32(n))
	case 250: // xvp: shut down, reboot
		return drop(4)
	case 251: // SetDesktopSize
		if len(b) < 8 {
			return nil, errNeedMore
		}
		return drop(8 + 16*uint32(b[6]))
	case 255: // QEMU
		if len(b) < 2 {
			return nil, errNeedMore
		}
		if b[1] != 0 {
			return nil, fmt.Errorf("unknown QEMU message %d", b[1])
		}
		return drop(12) // extended key event
	}
	return nil, fmt.Errorf("unknown message %d", b[0])
}
