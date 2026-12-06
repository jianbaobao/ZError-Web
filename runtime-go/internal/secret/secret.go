// Package secret stores the web deployment's configuration documents.
//
// The desktop app keeps `secure/vault.enc`, an AES-256-GCM blob whose master key
// lives in the OS secret service. Writing that file from a second process risks
// corrupting the user's existing configuration, so the web runtime keeps its own
// encrypted store instead:
//
//	$DATA/secure/store.key     32 random bytes, 0600
//	$DATA/secure/documents.enc AES-256-GCM(JSON), same envelope style as ZError
//
// Document secrets (API keys) are stored separately and referenced from the
// document with ZError's `{{secret:<id>}}` token, so the page never receives the
// real value; the proxy substitutes it when relaying a request.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// ErrMissing is returned when no key or document exists yet.
var ErrMissing = errors.New("尚未配置")

// ErrBadFormat is returned when the envelope cannot be decoded.
var ErrBadFormat = errors.New("密文格式错误")

// Secret is one stored credential.
type Secret struct {
	Value   string   `json:"value"`
	Kind    string   `json:"kind"`
	Origins []string `json:"origins"`
}

// Store is the encrypted document container.
type Store struct {
	dir string

	mu   sync.Mutex
	data *container
	aead cipher.AEAD
}

// container mirrors the JSON payload.
type container struct {
	Documents map[string]json.RawMessage `json:"documents"`
	Secrets   map[string]Secret          `json:"secrets"`
}

// New opens (or initialises) the store under dir.
func New(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	_ = os.Chmod(dir, 0o700)
	aead, err := loadAEAD(filepath.Join(dir, "store.key"))
	if err != nil {
		return nil, err
	}
	return &Store{dir: dir, aead: aead}, nil
}

// Read returns the document as raw JSON, or null when absent.
func (s *Store) Read(name string) (json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.load(); err != nil {
		return nil, err
	}
	raw, ok := s.data.Documents[name]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage("null"), nil
	}
	return append(json.RawMessage(nil), raw...), nil
}

// Write stores the document, extracting credentials into the secret map.
func (s *Store) Write(name string, value json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.load(); err != nil {
		return err
	}
	var generic any
	if len(value) > 0 {
		if err := json.Unmarshal(value, &generic); err != nil {
			return fmt.Errorf("配置格式错误")
		}
	}
	generic = s.protect(name, generic)
	encoded, err := json.Marshal(generic)
	if err != nil {
		return err
	}
	if s.data.Documents == nil {
		s.data.Documents = map[string]json.RawMessage{}
	}
	s.data.Documents[name] = json.RawMessage(encoded)
	return s.persist()
}

// Resolve replaces `{{secret:<id>}}` tokens with their values.
func (s *Store) Resolve(value string) (string, bool) {
	id, ok := tokenID(value)
	if !ok {
		return value, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.load(); err != nil {
		return value, false
	}
	secret, found := s.data.Secrets[id]
	if !found {
		return "", true
	}
	return secret.Value, true
}

// SecretLength reports the length of a stored credential (used by the UI to
// show "已保存（N 位）" without revealing it).
func (s *Store) SecretLength(reference string) int {
	id, ok := tokenID(reference)
	if !ok {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.load(); err != nil {
		return 0
	}
	return len(s.data.Secrets[id].Value)
}

// protect walks the document and moves credentials into the secret map,
// mirroring ZError's protected shape for model settings.
func (s *Store) protect(name string, value any) any {
	if name != "model_settings" || value == nil {
		return value
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return value
	}
	if s.data.Secrets == nil {
		s.data.Secrets = map[string]Secret{}
	}
	platforms, ok := obj["platforms"].([]any)
	if !ok {
		return value
	}
	for _, item := range platforms {
		platform, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id, _ := platform["id"].(string)
		if id == "" {
			continue
		}
		if key, ok := platform["apiKey"].(string); ok {
			platform["apiKey"] = s.putSecret("model/"+id+"/apiKey", key, "api", origin(platform["baseUrl"]))
		}
		if headers, ok := platform["customHeaders"].(map[string]any); ok {
			for header, raw := range headers {
				if !sensitiveHeader(header) {
					continue
				}
				text, ok := raw.(string)
				if !ok {
					continue
				}
				headers[header] = s.putSecret("model/"+id+"/header/"+header, text, "api", origin(platform["baseUrl"]))
			}
		}
	}
	return obj
}

func (s *Store) putSecret(id, value, kind string, origins []string) string {
	if value == "" {
		delete(s.data.Secrets, id)
		return ""
	}
	if _, isToken := tokenID(value); isToken {
		if existing, ok := s.data.Secrets[id]; ok {
			existing.Origins = origins
			s.data.Secrets[id] = existing
			return value
		}
		return ""
	}
	s.data.Secrets[id] = Secret{Value: value, Kind: kind, Origins: origins}
	return token(id)
}

// load decrypts the container into memory (no-op when already loaded).
func (s *Store) load() error {
	if s.data != nil {
		return nil
	}
	s.data = &container{}
	path := filepath.Join(s.dir, "documents.enc")
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	plain, err := s.open(string(raw))
	if err != nil {
		return err
	}
	if len(plain) == 0 {
		return nil
	}
	if err := json.Unmarshal(plain, s.data); err != nil {
		return ErrBadFormat
	}
	if s.data.Documents == nil {
		s.data.Documents = map[string]json.RawMessage{}
	}
	if s.data.Secrets == nil {
		s.data.Secrets = map[string]Secret{}
	}
	return nil
}

// persist encrypts and atomically replaces the container file.
func (s *Store) persist() error {
	plain, err := json.Marshal(s.data)
	if err != nil {
		return err
	}
	sealed, err := s.seal(plain)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".documents-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(sealed); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, filepath.Join(s.dir, "documents.enc"))
}

func (s *Store) seal(plain []byte) (string, error) {
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	out := s.aead.Seal(nonce, nonce, plain, []byte("documents"))
	return base64.StdEncoding.EncodeToString(out), nil
}

func (s *Store) open(encoded string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil || len(raw) < s.aead.NonceSize() {
		return nil, ErrBadFormat
	}
	size := s.aead.NonceSize()
	plain, err := s.aead.Open(nil, raw[:size], raw[size:], []byte("documents"))
	if err != nil {
		return nil, ErrBadFormat
	}
	return plain, nil
}

func loadAEAD(path string) (cipher.AEAD, error) {
	key, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, key, 0o600); err != nil {
			return nil, err
		}
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("密钥文件损坏，请删除 %s 后重新配置", path)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func token(id string) string { return "{{secret:" + id + "}}" }

func tokenID(value string) (string, bool) {
	if !strings.HasPrefix(value, "{{secret:") || !strings.HasSuffix(value, "}}") {
		return "", false
	}
	return strings.TrimSuffix(strings.TrimPrefix(value, "{{secret:"), "}}"), true
}

func sensitiveHeader(name string) bool {
	switch strings.ToLower(name) {
	case "authorization", "x-api-key", "api-key", "api_key", "x-auth-token", "cookie":
		return true
	}
	return false
}

// origin returns scheme://host:port for a URL, matching ZError's origin().
func origin(raw any) []string {
	text, ok := raw.(string)
	if !ok || text == "" {
		return nil
	}
	idx := strings.Index(text, "://")
	if idx <= 0 {
		return nil
	}
	rest := text[idx+3:]
	if cut := strings.IndexAny(rest, "/?#"); cut >= 0 {
		rest = rest[:cut]
	}
	scheme := strings.ToLower(text[:idx])
	if scheme != "http" && scheme != "https" {
		return nil
	}
	return []string{scheme + "://" + rest}
}