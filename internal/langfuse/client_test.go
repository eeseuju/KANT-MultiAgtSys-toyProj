package langfuse

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPromptRequestAndResponse(t *testing.T) {
	var gotPath, gotQuery, gotUser, gotPass string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.EscapedPath(), r.URL.RawQuery
		gotUser, gotPass, _ = r.BasicAuth()
		io.WriteString(w, `{"name":"x","version":3,"type":"text","prompt":"안녕 {{role}}","labels":["production"],"config":{}}`)
	}))
	defer ts.Close()
	c := New(ts.URL+"/", "pk", "sk") // 끝의 / 는 정리된다

	got, err := c.Prompt(context.Background(), "hr/tech", "")
	if err != nil || got != "안녕 {{role}}" {
		t.Fatalf("got %q, %v", got, err)
	}
	if gotPath != "/api/public/v2/prompts/hr%2Ftech" || gotQuery != "" {
		t.Errorf("경로 %q 쿼리 %q", gotPath, gotQuery)
	}
	if gotUser != "pk" || gotPass != "sk" {
		t.Errorf("Basic 인증 %q %q", gotUser, gotPass)
	}
	if _, err := c.Prompt(context.Background(), "tech", "staging"); err != nil || gotQuery != "label=staging" {
		t.Errorf("라벨 쿼리 %q, %v", gotQuery, err)
	}
}

func TestPromptErrors(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{"없는 프롬프트", 404, `{"message":"Prompt not found"}`, "HTTP 404"},
		{"인증 실패", 401, `{"message":"Invalid credentials"}`, "HTTP 401"},
		{"채팅형", 200, `{"name":"x","version":1,"type":"chat","prompt":[{"role":"system","content":"a"}]}`, "text 형이 아니다"},
		{"깨진 JSON", 200, `not json`, "invalid character"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				io.WriteString(w, tt.body)
			}))
			defer ts.Close()
			_, err := New(ts.URL, "pk", "sk").Prompt(context.Background(), "x", "")
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want %q 포함", err, tt.wantErr)
			}
		})
	}
}

func TestCreatePrompt(t *testing.T) {
	var got map[string]any
	var method, path string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusCreated) // 실제 서버는 등록에 201 을 준다
		io.WriteString(w, `{"name":"tech","version":2,"type":"text","prompt":"p","labels":["latest","production"]}`)
	}))
	defer ts.Close()
	v, labels, err := New(ts.URL, "pk", "sk").CreatePrompt(context.Background(), "tech", "본문 {{role}}", []string{"production"})
	if err != nil || v != 2 || strings.Join(labels, ",") != "latest,production" {
		t.Fatalf("v=%d labels=%v err=%v", v, labels, err)
	}
	if method != http.MethodPost || path != "/api/public/v2/prompts" {
		t.Errorf("%s %s", method, path)
	}
	if got["name"] != "tech" || got["type"] != "text" || got["prompt"] != "본문 {{role}}" {
		t.Errorf("요청 본문 %v", got)
	}
}

func TestNewFromEnv(t *testing.T) {
	t.Setenv("LANGFUSE_PUBLIC_KEY", "")
	t.Setenv("LANGFUSE_SECRET_KEY", "")
	if _, err := NewFromEnv(); err == nil {
		t.Fatal("키가 없으면 에러여야 함")
	}
	t.Setenv("LANGFUSE_PUBLIC_KEY", "pk")
	t.Setenv("LANGFUSE_SECRET_KEY", "sk")
	t.Setenv("LANGFUSE_HOST", "")
	c, err := NewFromEnv()
	if err != nil || c.BaseURL != "https://cloud.langfuse.com" {
		t.Fatalf("%+v, %v", c, err)
	}
}
