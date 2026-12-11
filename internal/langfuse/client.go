// [어댑터] Package langfuse 는 Langfuse REST API 의 클라이언트다.
package langfuse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const defaultHost = "https://cloud.langfuse.com"

// Client 는 Langfuse 공개 API 를 부른다. 인증은 공개 키/비밀 키를 쓰는 Basic 인증이다.
type Client struct {
	BaseURL   string
	PublicKey string
	SecretKey string
	HTTP      *http.Client
}

// New 는 10초 제한 시간을 가진 클라이언트를 만든다. baseURL 이 비면 Langfuse Cloud(EU)다.
func New(baseURL, publicKey, secretKey string) *Client {
	if baseURL == "" {
		baseURL = defaultHost
	}
	return &Client{
		BaseURL:   strings.TrimRight(baseURL, "/"),
		PublicKey: publicKey,
		SecretKey: secretKey,
		HTTP:      &http.Client{Timeout: 10 * time.Second},
	}
}

// NewFromEnv 는 LANGFUSE_HOST(선택), LANGFUSE_PUBLIC_KEY, LANGFUSE_SECRET_KEY 로 클라이언트를 만든다.
func NewFromEnv() (*Client, error) {
	pub, secret := os.Getenv("LANGFUSE_PUBLIC_KEY"), os.Getenv("LANGFUSE_SECRET_KEY")
	if pub == "" || secret == "" {
		return nil, errors.New("LANGFUSE_PUBLIC_KEY 와 LANGFUSE_SECRET_KEY 가 필요하다")
	}
	return New(os.Getenv("LANGFUSE_HOST"), pub, secret), nil
}

// promptResponse 는 프롬프트 조회·생성 응답에서 쓰는 부분이다.
type promptResponse struct {
	Name    string          `json:"name"`
	Version int             `json:"version"`
	Type    string          `json:"type"`
	Prompt  json.RawMessage `json:"prompt"` // text 형은 문자열, chat 형은 배열이라 type 을 보고 푼다
	Labels  []string        `json:"labels"`
}

// Prompt 는 name 프롬프트의 원문을 가져온다. label 이 비면 서버가 production 을 준다.
// 채팅형(chat) 프롬프트는 지원하지 않는다.
func (c *Client) Prompt(ctx context.Context, name, label string) (string, error) {
	path := "/api/public/v2/prompts/" + url.PathEscape(name) // 폴더 이름의 / 도 %2F 로 보낸다
	if label != "" {
		path += "?label=" + url.QueryEscape(label)
	}
	var p promptResponse
	if err := c.do(ctx, http.MethodGet, path, nil, &p); err != nil {
		return "", fmt.Errorf("프롬프트 %q 조회: %w", name, err)
	}
	if p.Type != "text" {
		return "", fmt.Errorf("프롬프트 %q 는 text 형이 아니다 (type=%q)", name, p.Type)
	}
	var text string
	if err := json.Unmarshal(p.Prompt, &text); err != nil {
		return "", fmt.Errorf("프롬프트 %q 본문: %w", name, err)
	}
	return text, nil
}

// CreatePrompt 는 name 프롬프트의 새 버전을 만든다. 같은 이름이면 버전이 하나 늘 뿐 이전 것은 남는다.
// 돌려주는 값은 서버가 매긴 버전과 실제로 붙은 라벨이다.
func (c *Client) CreatePrompt(ctx context.Context, name, text string, labels []string) (int, []string, error) {
	body := map[string]any{"name": name, "type": "text", "prompt": text, "labels": labels}
	var p promptResponse
	if err := c.do(ctx, http.MethodPost, "/api/public/v2/prompts", body, &p); err != nil {
		return 0, nil, fmt.Errorf("프롬프트 %q 등록: %w", name, err)
	}
	return p.Version, p.Labels, nil
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.PublicKey, c.SecretKey)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 { // 조회는 200, 등록은 201 이다(실서버에서 확인)
		msg := strings.TrimSpace(string(data))
		if len(msg) > 200 {
			msg = msg[:200] + "..."
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
	}
	return json.Unmarshal(data, out)
}
