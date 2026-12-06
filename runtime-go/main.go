// Package main implements zerror-fnos: the native fnOS/Linux adapter for ZError.
//
// It replaces the previous Python gateway + shell supervisor with a single
// statically linked Go binary that owns the whole runtime:
//
//	Xvfb  ──►  ZError (AppImage)  ──►  x11vnc  ──►  this process (HTTP/WS)
//
// Responsibilities:
//   - process supervision (Xvfb, ZError with auto restart, x11vnc)
//   - window fitting so the virtual screen always shows the full UI
//   - fnOS unified gateway: Unix socket + /app/zerror prefix + NAS auth headers
//   - standalone HTTP mode with password login and cookie sessions
//   - noVNC static assets, WebSocket ⇄ RFB proxy, file upload API
package main

import (
	"fmt"
	"os"

	"zerror-fnos/internal/cli"
)

// version is injected at build time with -ldflags "-X main.version=...".
var version = "2.15.0"

func main() {
	os.Exit(cli.Run(version, os.Args[1:]))
}

func init() {
	// Keep any accidental panic readable in the app log instead of a bare crash.
	if os.Getenv("ZERROR_DEBUG") == "" {
		return
	}
	fmt.Fprintln(os.Stderr, "zerror-fnos debug mode")
}
