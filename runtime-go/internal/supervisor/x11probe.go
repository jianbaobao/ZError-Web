package supervisor

import (
	"net"
	"strconv"
	"time"
)

// x11Probe performs a minimal X11 connection setup and reports whether the
// server answered with a success status. A plain TCP connect is not enough:
// any stray listener would satisfy it, and an X server sends nothing until it
// receives a setup request.
func x11Probe(network, addr string) bool {
	conn, err := net.DialTimeout(network, addr, 300*time.Millisecond)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(700 * time.Millisecond))

	// Little-endian setup: 'l', major=11, minor=0, auth name len, auth data len, pad.
	setup := []byte{'l', 0, 11, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	if _, err := conn.Write(setup); err != nil {
		return false
	}
	buf := make([]byte, 1)
	if _, err := conn.Read(buf); err != nil {
		return false
	}
	// 1 = connection accepted.
	return buf[0] == 1
}

func x11ProbeTCP(display int) bool {
	return x11Probe("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(6000+display)))
}

func x11ProbeUnix(display int) bool {
	return x11ProbeUnixPath("/tmp/.X11-unix/X" + strconv.Itoa(display))
}

func x11ProbeUnixPath(path string) bool {
	return x11Probe("unix", path)
}
