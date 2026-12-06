package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"zerror-fnos/internal/secret"
)

// Document helpers back ZError's secure_document_* and the read/write_config
// family (phase B, batch B6).

func (h *Handler) readDocument(name string) (any, error) {
	if h.secrets == nil {
		return nil, nil
	}
	raw, err := h.secrets.Read(name)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil
	}
	var value any
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&value); err != nil {
		return nil, secret.ErrBadFormat
	}
	return value, nil
}

func (h *Handler) writeDocument(name string, value any) (any, error) {
	if h.secrets == nil {
		return nil, nil
	}
	if name == "" {
		return nil, secret.ErrBadFormat
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if err := h.secrets.Write(name, json.RawMessage(encoded)); err != nil {
		return nil, err
	}
	return value, nil
}

// readDocumentText mirrors read_config / read_model_config, which return the
// document serialized as a string (empty when unset).
func (h *Handler) readDocumentText(name string) (string, error) {
	value, err := h.readDocument(name)
	if err != nil || value == nil {
		return "", err
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func (h *Handler) writeDocumentText(name, content string) error {
	if strings.TrimSpace(content) == "" {
		_, err := h.writeDocument(name, map[string]any{})
		return err
	}
	var value any
	dec := json.NewDecoder(strings.NewReader(content))
	dec.UseNumber()
	if err := dec.Decode(&value); err != nil {
		return secret.ErrBadFormat
	}
	_, err := h.writeDocument(name, value)
	return err
}

func (h *Handler) apiKeyLength(reference string) int {
	if h.secrets == nil {
		return 0
	}
	return h.secrets.SecretLength(reference)
}

// statusForSecret maps store errors to HTTP codes.
func statusForSecret(err error) int {
	switch {
	case err == nil:
		return http.StatusOK
	case err == secret.ErrBadFormat:
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}