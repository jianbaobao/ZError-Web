package ocs

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"zerror-fnos/internal/ai"
	"zerror-fnos/internal/secret"
	"zerror-fnos/internal/zdb"
)

// AIAnswerer gives the OCS server its AI fallback: read the saved model settings,
// ask the model, and store the result in the question bank so the next query
// hits it directly.
type AIAnswerer struct {
	store  *zdb.Store
	secret *secret.Store
	client *ai.Client
	save   bool
}

// NewAnswerer wires the model client to the stores.
func NewAnswerer(store *zdb.Store, secrets *secret.Store, save bool) *AIAnswerer {
	return &AIAnswerer{store: store, secret: secrets, client: ai.New(), save: save}
}

// Answer implements Server's Answerer interface.
func (a *AIAnswerer) Answer(ctx context.Context, title, options, queryType string, images []string) (string, int64, error) {
	raw, err := a.secret.Read("model_settings")
	if err != nil {
		return "", 0, err
	}
	model, err := ai.PickModel(json.RawMessage(raw), func(ref string) string {
		value, _ := a.secret.Resolve(ref)
		return value
	}, len(images) > 0)
	if err != nil {
		return "", 0, err
	}
	prompt := ai.BuildPrompt(title, options, queryType)
	answer, err := a.client.Answer(ctx, model, prompt, images)
	if err != nil {
		return "", 0, err
	}
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return "", 0, fmt.Errorf("模型没有给出答案")
	}

	var savedID int64
	if a.save {
		db, dbErr := a.store.Get()
		if dbErr == nil {
			questionType := queryType
			if questionType == "" {
				questionType = "single"
			}
			if row, addErr := db.AddQuestionFull(title, strPtr(options), &answer, strPtr(questionType), 0, true, 0, 0, 0); addErr == nil && row != nil {
				savedID = row.ID
			}
		}
	}
	return answer, savedID, nil
}

func strPtr(value string) *string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return &value
}