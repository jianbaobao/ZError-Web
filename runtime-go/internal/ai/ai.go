package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ErrNotConfigured means no usable model is set up yet.
var ErrNotConfigured = errors.New("尚未配置可用的答题模型")

// Resolver returns the plaintext secret for a stored token reference.
type Resolver func(reference string) string

// Model is the resolved platform + model pair used for answering.
type Model struct {
	PlatformID   string
	PlatformName string
	BaseURL      string
	Protocol     string
	ModelID      string
	APIKey       string
	Temperature  float64
	MaxTokens    int
}

// AIModel mirrors the persisted model entry.
type AIModel struct {
	ID          string  `json:"id"`
	ModelID     string  `json:"modelId"`
	DisplayName string  `json:"displayName"`
	Enabled     *bool   `json:"enabled"`
	Temperature float64 `json:"temperature"`
	MaxTokens   int     `json:"maxTokens"`
	Category    string  `json:"category"`
	HasVision   bool    `json:"hasVision"`
}

// Platform mirrors the persisted platform entry.
type Platform struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	BaseURL       string            `json:"baseUrl"`
	APIKey        string            `json:"apiKey"`
	Enabled       *bool             `json:"enabled"`
	APIProtocol   string            `json:"apiProtocol"`
	CustomHeaders map[string]string `json:"customHeaders"`
	IsRemote      bool              `json:"isRemote"`
	Models        []AIModel         `json:"models"`
}

// Settings is the subset of model_settings this package reads.
type Settings struct {
	SelectedTextModels []string   `json:"selectedTextModels"`
	SelectedTextModel  string     `json:"selectedTextModel"`
	Platforms          []Platform `json:"platforms"`
	DeepseekAPIKey     string     `json:"deepseekApiKey"`
}

// Client calls the model.
type Client struct {
	http *http.Client
}

// New builds a client with a generous timeout for reasoning models.
func New() *Client {
	return &Client{http: &http.Client{Timeout: 120 * time.Second}}
}

func (m AIModel) visionCapable() bool {
	return m.HasVision || m.Category == "vision"
}

// PickModel chooses the answer model. With needsVision set, only models that
// declare image support are considered.
func PickModel(raw json.RawMessage, resolve Resolver, needsVision bool) (*Model, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, ErrNotConfigured
	}
	var settings Settings
	if err := json.Unmarshal(raw, &settings); err != nil {
		return nil, fmt.Errorf("模型配置无法解析: %w", err)
	}
	wanted := settings.SelectedTextModels
	if len(wanted) == 0 && settings.SelectedTextModel != "" {
		wanted = []string{settings.SelectedTextModel}
	}

	findModel := func(id string) *Model {
		for _, platform := range settings.Platforms {
			if platform.Enabled != nil && !*platform.Enabled {
				continue
			}
			for _, model := range platform.Models {
				if model.ID != id && model.ModelID != id {
					continue
				}
				if model.Enabled != nil && !*model.Enabled {
					continue
				}
				if needsVision && !model.visionCapable() {
					continue
				}
				return buildModel(platform, model, resolve)
			}
		}
		return nil
	}

	for _, id := range wanted {
		if model := findModel(id); model != nil {
			return model, nil
		}
	}
	for _, platform := range settings.Platforms {
		if platform.Enabled != nil && !*platform.Enabled {
			continue
		}
		for _, model := range platform.Models {
			if model.Category == "summary" {
				continue
			}
			if model.Enabled != nil && !*model.Enabled {
				continue
			}
			if needsVision && !model.visionCapable() {
				continue
			}
			return buildModel(platform, model, resolve), nil
		}
	}
	if needsVision {
		return nil, fmt.Errorf("%w：图片题需要视觉模型", ErrNotConfigured)
	}
	return nil, ErrNotConfigured
}

func buildModel(platform Platform, model AIModel, resolve Resolver) *Model {
	key := platform.APIKey
	if key != "" && resolve != nil {
		key = resolve(key)
	}
	modelID := model.ModelID
	if modelID == "" {
		modelID = model.ID
	}
	maxTokens := model.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 2048
	}
	return &Model{
		PlatformID:   platform.ID,
		PlatformName: platform.Name,
		BaseURL:      strings.TrimRight(platform.BaseURL, "/"),
		Protocol:     platform.APIProtocol,
		ModelID:      modelID,
		APIKey:       key,
		Temperature:  model.Temperature,
		MaxTokens:    maxTokens,
	}
}

// BuildPrompt reproduces ZError's answering prompt.
func BuildPrompt(title, options, queryType string) string {
	var b strings.Builder
	b.WriteString("你是一个专业的答题助手。请按以下要求作答：\n")
	b.WriteString("1. 先在内部完成审题与推理（可简要），再给出最终答案。\n")
	b.WriteString("2. 最后一行输出**唯一**一个 JSON 对象，不要用 markdown 代码块包裹，JSON 前后不要附加说明。\n")
	b.WriteString("3. JSON 格式严格为：{\"answer\": \"最终答案\"}\n")
	b.WriteString("4. answer 只写答案正文本身：选择题必须与【选项】中去掉「A.」「B.」后的文字完全一致；判断题只写「正确」或「错误」；填空题只写填空内容。\n")
	b.WriteString("5. 严禁把选项字母写进 answer：不要写 A/B/C/D，不要写「B. 传动角」「D. meeting」，应直接写「传动角」「meeting」。不要把分析过程写进 answer。\n\n")
	if t := strings.TrimSpace(queryType); t != "" {
		fmt.Fprintf(&b, "【题目类型字段：%s】\n", t)
	}
	fmt.Fprintf(&b, "【题目】\n%s\n", title)
	if o := strings.TrimSpace(options); o != "" {
		fmt.Fprintf(&b, "【选项】\n%s\n", o)
	}
	b.WriteString("\n请作答，并在最后输出答案 JSON：")
	return b.String()
}

// Answer asks the model and returns the parsed answer text.
func (c *Client) Answer(ctx context.Context, model *Model, prompt string, images []string) (string, error) {
	if model.APIKey == "" {
		return "", ErrNotConfigured
	}
	if model.BaseURL == "" {
		return "", ErrNotConfigured
	}
	if model.Protocol == "anthropic" {
		return c.answerAnthropic(ctx, model, prompt, images)
	}
	return c.answerOpenAI(ctx, model, prompt, images)
}

func (c *Client) answerOpenAI(ctx context.Context, model *Model, prompt string, images []string) (string, error) {
	payload := map[string]any{
		"model":      model.ModelID,
		"messages":   []map[string]any{{"role": "user", "content": openAIContent(prompt, images)}},
		"max_tokens": model.MaxTokens,
	}
	if model.Temperature > 0 {
		payload["temperature"] = model.Temperature
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	url := model.BaseURL
	if !strings.HasSuffix(url, "/chat/completions") {
		url += "/chat/completions"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+model.APIKey)

	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("模型返回 %d: %s", resp.StatusCode, truncate(string(raw), 200))
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("模型响应无法解析: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return "", fmt.Errorf("模型没有返回内容")
	}
	return ExtractAnswer(parsed.Choices[0].Message.Content), nil
}

func (c *Client) answerAnthropic(ctx context.Context, model *Model, prompt string, images []string) (string, error) {
	payload := map[string]any{
		"model":      model.ModelID,
		"max_tokens": model.MaxTokens,
		"messages":   []map[string]any{{"role": "user", "content": anthropicContent(prompt, images)}},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	url := model.BaseURL
	if !strings.HasSuffix(url, "/messages") {
		url += "/v1/messages"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", model.APIKey)
	req.Header.Set("anthropic-version", "2023-06-01")

	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("模型返回 %d: %s", resp.StatusCode, truncate(string(raw), 200))
	}
	var parsed struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("模型响应无法解析: %w", err)
	}
	var text strings.Builder
	for _, part := range parsed.Content {
		if part.Type == "text" {
			text.WriteString(part.Text)
		}
	}
	return ExtractAnswer(text.String()), nil
}

// ExtractAnswer pulls the trailing {"answer": "..."} object out of the reply,
// falling back to the last non-empty line.
func ExtractAnswer(content string) string {
	trimmed := strings.TrimSpace(content)
	if idx := strings.LastIndex(trimmed, "{"); idx >= 0 {
		var parsed struct {
			Answer string `json:"answer"`
		}
		if err := json.Unmarshal([]byte(trimmed[idx:]), &parsed); err == nil && strings.TrimSpace(parsed.Answer) != "" {
			return strings.TrimSpace(parsed.Answer)
		}
	}
	lines := strings.Split(trimmed, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			return line
		}
	}
	return ""
}

// openAIContent builds the multimodal content array expected by
// OpenAI-compatible chat endpoints; plain text when there are no images.
func openAIContent(prompt string, images []string) any {
	if len(images) == 0 {
		return prompt
	}
	parts := make([]map[string]any, 0, len(images)+1)
	parts = append(parts, map[string]any{"type": "text", "text": prompt})
	for _, image := range images {
		url := image
		if !strings.HasPrefix(url, "data:") && !strings.HasPrefix(url, "http") {
			url = "data:image/png;base64," + url
		}
		parts = append(parts, map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": url},
		})
	}
	return parts
}

// anthropicContent builds the Messages API content blocks.
func anthropicContent(prompt string, images []string) any {
	if len(images) == 0 {
		return prompt
	}
	parts := make([]map[string]any, 0, len(images)+1)
	for _, image := range images {
		mediaType := "image/png"
		data := image
		if idx := strings.Index(image, "base64,"); idx >= 0 {
			if semi := strings.Index(image[:idx], "image/"); semi >= 0 {
				mediaType = image[semi:idx]
			}
			data = image[idx+len("base64,"):]
		}
		parts = append(parts, map[string]any{
			"type": "image",
			"source": map[string]any{
				"type":       "base64",
				"media_type": mediaType,
				"data":       data,
			},
		})
	}
	parts = append(parts, map[string]any{"type": "text", "text": prompt})
	return parts
}

func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "…"
}