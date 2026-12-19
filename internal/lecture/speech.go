package lecture

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"
)

var ErrNoSpeech = errors.New("в аудиозаписи не удалось распознать речь")

const speechAPI = "https://stt.api.cloud.yandex.net/stt/v3/"

func (c Cloud) Recognize(ctx context.Context, key string) (string, error) {
	body := map[string]any{
		"uri": c.object(key),
		"recognitionModel": map[string]any{"model": "general",
			"audioFormat":         map[string]any{"containerAudio": map[string]string{"containerAudioType": "OGG_OPUS"}},
			"textNormalization":   map[string]string{"textNormalization": "TEXT_NORMALIZATION_ENABLED"},
			"audioProcessingType": "FULL_DATA",
		},
	}
	var op struct{ ID string }
	if err := c.json(ctx, speechAPI+"recognizeFileAsync", body, &op); err != nil {
		return "", err
	}
	if op.ID == "" {
		return "", errors.New("SpeechKit не вернул идентификатор операции")
	}
	return op.ID, nil
}

func (c Cloud) Ready(ctx context.Context, id string) (bool, error) {
	var status struct {
		Done  bool
		Error *struct{ Code int }
	}
	err := c.json(ctx, "https://operation.api.cloud.yandex.net/operations/"+url.PathEscape(id), nil, &status)
	if err != nil {
		return false, err
	}
	if status.Error != nil {
		return false, fmt.Errorf("распознавание не удалось, код %d", status.Error.Code)
	}
	return status.Done, nil
}

func (c Cloud) Transcript(ctx context.Context, id string) (string, error) {
	r, err := c.request(ctx, "GET", speechAPI+"getRecognition?operationId="+url.QueryEscape(id), "", nil)
	if err != nil {
		return "", err
	}
	defer r.Close()
	return parseTranscript(r)
}

type phrase struct {
	Text  string
	Start int64 `json:"startTimeMs,string"`
}
type alternatives struct{ Alternatives []phrase }

func parseTranscript(r io.Reader) (string, error) {
	dec := json.NewDecoder(r)
	var parts, normalized []phrase
	for {
		var event struct {
			Error  json.RawMessage
			Result struct {
				Final           alternatives
				FinalRefinement struct{ NormalizedText alternatives }
			}
		}
		err := dec.Decode(&event)
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		if len(event.Error) > 0 {
			return "", errors.New("SpeechKit вернул ошибку чтения расшифровки")
		}
		if variants := event.Result.Final.Alternatives; len(variants) > 0 {
			parts = append(parts, variants[0])
		}
		if variants := event.Result.FinalRefinement.NormalizedText.Alternatives; len(variants) > 0 && strings.TrimSpace(variants[0].Text) != "" {
			normalized = append(normalized, variants[0])
		}
	}
	// SpeechKit возвращает фразы дважды. Не смешиваем исходный текст и его нормализацию.
	if len(normalized) > 0 && (len(normalized) == len(parts) || len(parts) == 0) {
		parts = normalized
	}
	sort.SliceStable(parts, func(i, j int) bool { return parts[i].Start < parts[j].Start })
	var lines []string
	for _, p := range parts {
		if s := strings.TrimSpace(p.Text); s != "" {
			lines = append(lines, s)
		}
	}
	if len(lines) == 0 {
		return "", ErrNoSpeech
	}
	return strings.Join(lines, "\n"), nil
}
