package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config is the fully resolved runtime configuration. Every value can be
// overridden with an environment variable so the same binary works for
// fnOS (gateway mode) and plain Linux (port mode).
type Config struct {
	Root    string // bundle root: contains bin/, lib/, share/, App/
	Data    string // writable state: app/, home/, logs/, secure/, uploads/
	Port    int    // TCP port, 0 disables the TCP listener
	Bind    string // TCP bind address
	Socket  string // Unix socket path (fnOS gateway), empty disables it
	Prefix  string // URL prefix, e.g. /app/zerror
	Gateway bool   // trust fnOS gateway headers on the Unix socket
	ScreenW int
	ScreenH int
	WebApp  string // optional built SPA directory; empty means noVNC mode
}

const (
	// DefaultPort matches the manifest service_port for port mode.
	DefaultPort = 6080
	// DefaultPrefix is the stable fnOS gateway path declared in app/ui/config.
	DefaultPrefix = "/app/zerror"
)

// Load resolves the configuration from the environment and the executable
// location. It never fails: invalid values fall back to defaults and are
// reported through the returned warnings.
func Load() (cfg *Config, warnings []string, err error) {
	root, err := resolveRoot()
	if err != nil {
		return nil, nil, err
	}

	cfg = &Config{
		Root:    root,
		Port:    envInt("ZERROR_WEB_PORT", DefaultPort, &warnings),
		Bind:    envStr("ZERROR_WEB_BIND", "0.0.0.0"),
		Socket:  envStr("ZERROR_WEB_SOCKET", ""),
		Prefix:  strings.TrimRight(envStr("ZERROR_WEB_PREFIX", ""), "/"),
		Gateway: envBool("ZERROR_GATEWAY", false),
		ScreenW: 1440,
		ScreenH: 900,
		WebApp:  envStr("ZERROR_WEB_APP", ""),
	}

	cfg.Data = envStr("ZERROR_WEB_DATA", filepath.Join(root, "data"))
	if !filepath.IsAbs(cfg.Data) {
		cfg.Data = filepath.Join(root, cfg.Data)
	}

	// fnOS uses ZERROR_WEB_SOCKET to switch to gateway mode; make the other
	// gateway defaults implicit so cmd/main only has to set the socket.
	if cfg.Socket != "" {
		cfg.Gateway = true
		if cfg.Prefix == "" {
			cfg.Prefix = DefaultPrefix
		}
	}
	if strings.HasPrefix(cfg.Prefix, "/") == false && cfg.Prefix != "" {
		cfg.Prefix = "/" + cfg.Prefix
	}

	if screen := envStr("ZERROR_SCREEN", "1440x900"); screen != "" {
		w, h, ok := parseScreen(screen)
		if !ok {
			warnings = append(warnings, fmt.Sprintf("ZERROR_SCREEN %q is invalid, using 1440x900", screen))
			w, h = 1440, 900
		}
		cfg.ScreenW, cfg.ScreenH = w, h
	}
	return cfg, warnings, nil
}

// resolveRoot finds the bundle root. The binary normally lives in
// <root>/bin/zerror-fnos, so the root is its parent directory. A sibling
// runtime/ layout (source checkout) is also supported for development.
func resolveRoot() (string, error) {
	if v := os.Getenv("ZERROR_ROOT"); v != "" {
		return filepath.Abs(v)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	dir := filepath.Dir(exe)
	if filepath.Base(dir) == "bin" {
		return filepath.Dir(dir), nil
	}
	return dir, nil
}

// Logs, Secure, Uploads, AppDir, Home are the derived state directories.
func (c *Config) Logs() string    { return filepath.Join(c.Data, "logs") }
func (c *Config) Secure() string  { return filepath.Join(c.Data, "secure") }
// Files is the user file store used by the web UI import/export.
func (c *Config) Files() string { return filepath.Join(c.Data, "files") }

// Uploads is the share-upload directory.
func (c *Config) Uploads() string { return filepath.Join(c.Data, "uploads") }
func (c *Config) AppDir() string  { return filepath.Join(c.Data, "app") }
func (c *Config) Home() string    { return filepath.Join(c.Data, "home") }
func (c *Config) RunDir() string  { return filepath.Join(c.Data, "run") }
func (c *Config) TmpDir() string  { return filepath.Join(c.Data, "tmp") }
func (c *Config) WebRoot() string { return filepath.Join(c.Root, "share", "novnc") }

// SPA returns the built web-app directory, or "" when running in noVNC mode.
func (c *Config) SPA() string { return c.WebApp }
func (c *Config) PIDFile() string { return filepath.Join(c.Data, "zerror-fnos.pid") }

func (c *Config) Screen() string { return fmt.Sprintf("%dx%d", c.ScreenW, c.ScreenH) }

// BaseURL is the URL prefix used by generated pages ("/" or "/app/zerror/").
func (c *Config) BaseURL() string {
	if c.Prefix == "" {
		return "/"
	}
	return c.Prefix + "/"
}

func envStr(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return def
}

func envInt(key string, def int, warnings *[]string) int {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 || v > 65535 {
		*warnings = append(*warnings, fmt.Sprintf("%s=%q is invalid, using %d", key, raw, def))
		return def
	}
	return v
}

func envBool(key string, def bool) bool {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return def
	}
	switch strings.ToLower(raw) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	return def
}

func parseScreen(s string) (int, int, bool) {
	parts := strings.SplitN(strings.ToLower(s), "x", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}
	w, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	h, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || w < 800 || h < 600 || w > 7680 || h > 4320 {
		return 0, 0, false
	}
	return w, h, true
}
