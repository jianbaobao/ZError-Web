package gateway

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"zerror-fnos/internal/logx"
)

// WebSocket ⇄ RFB bridge.
//
// noVNC talks WebSocket to us; x11vnc speaks raw RFB over TCP. A plain HTTP
// reverse proxy cannot translate between the two, so this file implements the
// minimal RFC 6455 server side plus a bidirectional copy.

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

type wsConn struct {
	conn net.Conn
	rd   *bufio.Reader
	wmu  sync.Mutex
}

// ServeWS upgrades the request and pipes it to the VNC server.
func ServeWS(w http.ResponseWriter, r *http.Request, vncAddr string, log *logx.Logger) {
	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.Error(w, "expected websocket", http.StatusBadRequest)
		return
	}

	vnc, err := net.DialTimeout("tcp", vncAddr, 10*time.Second)
	if err != nil {
		log.Printf("websocket: cannot reach VNC: %v", err)
		http.Error(w, "vnc unavailable", http.StatusBadGateway)
		return
	}

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		vnc.Close()
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	conn, rw, err := hijacker.Hijack()
	if err != nil {
		vnc.Close()
		return
	}

	sum := sha1.Sum([]byte(key + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	var head strings.Builder
	head.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	head.WriteString("Upgrade: websocket\r\n")
	head.WriteString("Connection: Upgrade\r\n")
	head.WriteString("Sec-WebSocket-Accept: " + accept + "\r\n")
	if proto := r.Header.Get("Sec-WebSocket-Protocol"); proto != "" {
		head.WriteString("Sec-WebSocket-Protocol: " + strings.TrimSpace(strings.Split(proto, ",")[0]) + "\r\n")
	}
	head.WriteString("\r\n")
	if _, err := conn.Write([]byte(head.String())); err != nil {
		conn.Close()
		vnc.Close()
		return
	}

	ws := &wsConn{conn: conn, rd: rw.Reader}
	log.Printf("websocket open from %s", r.RemoteAddr)
	bridge(ws, vnc)
	_ = vnc.Close()
	_ = conn.Close()
	log.Printf("websocket closed from %s", r.RemoteAddr)
}

// bridge copies frames both ways until either side closes.
func bridge(ws *wsConn, vnc net.Conn) {
	done := make(chan struct{}, 2)

	go func() { // client → VNC
		defer func() { done <- struct{}{} }()
		for {
			opcode, payload, err := ws.readFrame()
			if err != nil {
				return
			}
			switch opcode {
			case 0x8: // close
				return
			case 0x9: // ping
				if err := ws.writeFrame(0xA, payload); err != nil {
					return
				}
			case 0x1, 0x2, 0x0: // text/binary/continuation
				if len(payload) > 0 {
					if _, err := vnc.Write(payload); err != nil {
						return
					}
				}
			}
		}
	}()

	go func() { // VNC → client
		defer func() { done <- struct{}{} }()
		buf := make([]byte, 32<<10)
		for {
			n, err := vnc.Read(buf)
			if n > 0 {
				if werr := ws.writeFrame(0x2, buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				if !errors.Is(err, io.EOF) {
					// connection reset is normal during shutdown
					_ = err
				}
				return
			}
		}
	}()

	<-done
}

// readFrame decodes one client frame (always masked per RFC 6455).
func (w *wsConn) readFrame() (byte, []byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(w.rd, hdr[:]); err != nil {
		return 0, nil, err
	}
	fin := hdr[0]&0x80 != 0
	opcode := hdr[0] & 0x0F
	masked := hdr[1]&0x80 != 0
	length := uint64(hdr[1] & 0x7F)

	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(w.rd, ext[:]); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(w.rd, ext[:]); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	if length > 8<<20 {
		return 0, nil, errors.New("frame too large")
	}

	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(w.rd, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(w.rd, payload); err != nil {
		return 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	if !fin {
		// Continuation frames are handled by the caller as opaque payloads;
		// noVNC sends small control messages, so fragmented data is rare.
		return opcode, payload, nil
	}
	return opcode, payload, nil
}

// writeFrame writes one unmasked server frame.
func (w *wsConn) writeFrame(opcode byte, payload []byte) error {
	w.wmu.Lock()
	defer w.wmu.Unlock()
	header := make([]byte, 0, 10)
	header = append(header, 0x80|opcode)
	n := len(payload)
	switch {
	case n < 126:
		header = append(header, byte(n))
	case n < 65536:
		header = append(header, 126, byte(n>>8), byte(n))
	default:
		header = append(header, 127)
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		header = append(header, ext[:]...)
	}
	if _, err := w.conn.Write(header); err != nil {
		return err
	}
	if n > 0 {
		_, err := w.conn.Write(payload)
		return err
	}
	return nil
}
