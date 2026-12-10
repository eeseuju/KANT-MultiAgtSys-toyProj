package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const DefaultModel = "gpt-6-luna"

// HTTPLlm 은 OpenAI 호환 chat/completions 형식으로 LLM 모델을 부르는 구현이다.
type HTTPLlm struct {
	baseURL string
	apiKey  string
	model   string
	client  *http.Client
}

var _ Llm = (*HTTPLlm)(nil)

func NewHTTP(baseURL, apiKey, model string) *HTTPLlm {
	return &HTTPLlm{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		model:   model,
		client:  &http.Client{Timeout: 60 * time.Second},
	}
}

// NewHTTPFromEnv 는 LLM_BASE_URL, LLM_API_KEY, (선택) LLM_MODEL 환경 변수에서 설정을 읽는다.
func NewHTTPFromEnv() (*HTTPLlm, error) {
	base, key := os.Getenv("LLM_BASE_URL"), os.Getenv("LLM_API_KEY")
	if base == "" || key == "" {
		return nil, errors.New("LLM_BASE_URL 과 LLM_API_KEY 가 필요하다")
	}
	model := os.Getenv("LLM_MODEL")
	if model == "" {
		model = DefaultModel
	}
	return NewHTTP(base, key, model), nil
}

type chatRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
}

// chatMessage 는 요청용이다. 이미지가 없으면 Content 는 문자열, 있으면 [글, 이미지...] 목록(OpenAI 호환 형식).
type chatMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type contentPart struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *imageURL `json:"image_url,omitempty"`
}

type imageURL struct {
	URL string `json:"url"`
}

func toChatMessage(m Message) chatMessage {
	if len(m.Images) == 0 {
		return chatMessage{Role: m.Role, Content: m.Content}
	}
	parts := []contentPart{{Type: "text", Text: m.Content}}
	for _, im := range m.Images {
		parts = append(parts, contentPart{Type: "image_url", ImageURL: &imageURL{URL: "data:" + im.MIME + ";base64," + base64.StdEncoding.EncodeToString(im.Data)}})
	}
	return chatMessage{Role: m.Role, Content: parts}
}

type chatResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

func (l *HTTPLlm) Chat(ctx context.Context, msgs []Message) (Response, error) {
	reqBody := chatRequest{Model: l.model}
	for _, m := range msgs {
		reqBody.Messages = append(reqBody.Messages, toChatMessage(m))
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return Response{}, fmt.Errorf("요청 만들기 실패: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return Response{}, fmt.Errorf("요청 만들기 실패: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+l.apiKey)

	resp, err := l.client.Do(req)
	if err != nil {
		return Response{}, fmt.Errorf("LLM 호출 실패: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20)) // 1MB 까지만 읽는다
	if err != nil {
		return Response{}, fmt.Errorf("응답 읽기 실패: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return Response{}, &APIError{StatusCode: resp.StatusCode, Body: string(body)}
	}

	var out chatResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return Response{}, fmt.Errorf("응답 해석 실패: %w", err)
	}
	if len(out.Choices) == 0 {
		return Response{}, errors.New("응답에 choices가 없다")
	}
	return Response{
		Text:  out.Choices[0].Message.Content,
		Model: out.Model,
		Usage: Usage{InputTokens: out.Usage.PromptTokens, OutputTokens: out.Usage.CompletionTokens},
	}, nil
}
