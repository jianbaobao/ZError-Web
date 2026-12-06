package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// iterations keeps login latency reasonable on weak NAS CPUs.
	iterations = 150_000
	keyLen     = 32
	saltLen    = 16
	// SessionTTL is how long a login stays valid.
	SessionTTL = 30 * 24 * time.Hour
)

// ErrNoPassword means the password file is missing.
var ErrNoPassword = errors.New("password not configured")

// Store holds the password hash and the cookie signing key.
type Store struct {
	dir string

	mu     sync.RWMutex
	hash   []byte
	salt   []byte
	secret []byte

	failures map[string][]time.Time
}

// New opens (and bootstraps) the auth store inside dir.
func New(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, failures: map[string][]time.Time{}}
	if err := s.loadSecret(); err != nil {
		return nil, err
	}
	if err := s.loadPassword(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return s, nil
}

func (s *Store) secretPath() string   { return filepath.Join(s.dir, "session.key") }
func (s *Store) passwordPath() string { return filepath.Join(s.dir, "webpass") }

func (s *Store) loadSecret() error {
	data, err := os.ReadFile(s.secretPath())
	if err == nil && len(data) >= 32 {
		s.secret = data[:32]
		return nil
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return err
	}
	if err := os.WriteFile(s.secretPath(), secret, 0o600); err != nil {
		return err
	}
	s.secret = secret
	return nil
}

// loadPassword parses "pbkdf2$<iter>$<saltB64>$<hashB64>".
func (s *Store) loadPassword() error {
	data, err := os.ReadFile(s.passwordPath())
	if err != nil {
		return err
	}
	parts := strings.Split(strings.TrimSpace(string(data)), "$")
	if len(parts) != 4 || parts[0] != "pbkdf2" {
		return fmt.Errorf("malformed password file")
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 1000 {
		return fmt.Errorf("malformed password iterations")
	}
	salt, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil {
		return fmt.Errorf("malformed password salt")
	}
	hash, err := base64.StdEncoding.DecodeString(parts[3])
	if err != nil {
		return fmt.Errorf("malformed password hash")
	}
	s.mu.Lock()
	s.hash, s.salt = hash, salt
	s.mu.Unlock()
	return nil
}

// SetPassword hashes and persists a new password.
func (s *Store) SetPassword(pw string) error {
	if len(pw) < 1 {
		return errors.New("password must not be empty")
	}
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	hash := pbkdf2SHA256([]byte(pw), salt, iterations, keyLen)
	body := fmt.Sprintf("pbkdf2$%d$%s$%s", iterations,
		base64.StdEncoding.EncodeToString(salt),
		base64.StdEncoding.EncodeToString(hash))
	tmp := s.passwordPath() + ".tmp"
	if err := os.WriteFile(tmp, []byte(body+"\n"), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.passwordPath()); err != nil {
		return err
	}
	s.mu.Lock()
	s.hash, s.salt = hash, salt
	s.mu.Unlock()
	return nil
}

// HasPassword reports whether a password has been configured.
func (s *Store) HasPassword() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.hash) > 0
}

// Check verifies a password in constant time.
func (s *Store) Check(pw string) bool {
	s.mu.RLock()
	hash, salt := s.hash, s.salt
	s.mu.RUnlock()
	if len(hash) == 0 {
		return false
	}
	got := pbkdf2SHA256([]byte(pw), salt, iterations, len(hash))
	return subtle.ConstantTimeCompare(got, hash) == 1
}

// IssueSession returns a signed cookie value valid for SessionTTL.
func (s *Store) IssueSession() string {
	exp := time.Now().Add(SessionTTL).Unix()
	payload := strconv.FormatInt(exp, 10)
	return payload + "." + s.sign(payload)
}

// ValidSession reports whether the cookie value is authentic and unexpired.
func (s *Store) ValidSession(value string) bool {
	payload, mac, ok := strings.Cut(value, ".")
	if !ok || payload == "" || mac == "" {
		return false
	}
	if !hmac.Equal([]byte(mac), []byte(s.sign(payload))) {
		return false
	}
	exp, err := strconv.ParseInt(payload, 10, 64)
	if err != nil {
		return false
	}
	return time.Now().Unix() < exp
}

func (s *Store) sign(payload string) string {
	m := hmac.New(sha256.New, s.secret)
	_, _ = m.Write([]byte("zerror-session|" + payload))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// AllowAttempt implements a sliding-window login rate limit per client.
func (s *Store) AllowAttempt(client string) bool {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.failures[client][:0]
	for _, ts := range s.failures[client] {
		if now.Sub(ts) < 5*time.Minute {
			kept = append(kept, ts)
		}
	}
	s.failures[client] = kept
	return len(kept) < 10
}

// RecordFailure notes a failed login attempt.
func (s *Store) RecordFailure(client string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures[client] = append(s.failures[client], time.Now())
}

// ResetFailures clears the counter after a successful login.
func (s *Store) ResetFailures(client string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.failures, client)
}

// pbkdf2SHA256 is a minimal PBKDF2-HMAC-SHA256 (RFC 8018) so the binary has
// no external dependencies.
func pbkdf2SHA256(password, salt []byte, iter, keyLength int) []byte {
	hLen := sha256.Size
	blocks := (keyLength + hLen - 1) / hLen
	out := make([]byte, 0, blocks*hLen)
	buf := make([]byte, 4)
	for block := 1; block <= blocks; block++ {
		binary.BigEndian.PutUint32(buf, uint32(block))
		mac := hmac.New(sha256.New, password)
		_, _ = mac.Write(salt)
		_, _ = mac.Write(buf)
		u := mac.Sum(nil)
		t := make([]byte, len(u))
		copy(t, u)
		for i := 1; i < iter; i++ {
			mac.Reset()
			_, _ = mac.Write(u)
			u = mac.Sum(u[:0])
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLength]
}
