package gateway

import (
	"net"
	"os"
	"path/filepath"
)

// ListenUnix creates the fnOS gateway socket. The socket is world-writable so
// the bundled fnOS gateway (running as another user) can connect; the path
// lives under the app target directory and is only reachable on the NAS host.
func ListenUnix(path string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	_ = os.Chmod(path, 0o666)
	return ln, nil
}
