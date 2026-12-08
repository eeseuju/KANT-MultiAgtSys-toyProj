package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMockRepliesInOrder(t *testing.T) {
	m := NewMock("하나", "둘")
	ctx := context.Background()
	r1, err := m.Chat(ctx, []Message{{Role: "user", Content: "안녕"}})
	if err != nil || r1.Text != "하나" || r1.Usage.InputTokens != 2 || r1.Usage.OutputTokens != 2 {
		t.Fatalf("첫 응답: %v %+v", err, r1)
	}
	r2, _ := m.Chat(ctx, nil)
	if r2.Text != "둘" {
		t.Fatalf("둘째 응답: %+v", r2)
	}
	if _, err := m.Chat(ctx, nil); !errors.Is(err, ErrMockExhausted) {
		t.Fatalf("다 쓰면 ErrMockExhausted 여야 함: %v", err)
	}
	if calls := m.Calls(); len(calls) != 3 || calls[0][0].Content != "안녕" {
		t.Fatalf("호출 기록: %+v", calls)
	}
}

func TestMockConcurrent(t *testing.T) {
	m := NewMock("a", "b", "c", "d")
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := m.Chat(context.Background(), nil); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if len(m.Calls()) != 4 {
		t.Fatalf("호출 수: %d", len(m.Calls()))
	}
}

func TestMockCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewMock("x").Chat(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("취소된 컨텍스트: %v", err)
	}
}

func TestHTTPChat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("요청 경로: %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("Authorization 헤더가 이상함")
		}
		var got chatRequest
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		if got.Model != "gpt-6-luna" || len(got.Messages) != 2 || got.Messages[1].Content != "질문" {
			t.Errorf("요청 본문: %+v", got)
		}
		w.Write([]byte(`{"model":"gpt-6-luna","choices":[{"message":{"role":"assistant","content":"답변"}}],"usage":{"prompt_tokens":11,"completion_tokens":7}}`))
	}))
	defer srv.Close()

	l := NewHTTP(srv.URL+"/v1/", "test-key", DefaultModel) // 끝의 / 는 제거돼야 한다
	got, err := l.Chat(context.Background(), []Message{{Role: "system", Content: "규칙"}, {Role: "user", Content: "질문"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "답변" || got.Model != "gpt-6-luna" || got.Usage != (Usage{11, 7}) {
		t.Fatalf("응답: %+v", got)
	}
}

func TestHTTP429IsNotRetried(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "quota exceeded", http.StatusTooManyRequests)
	}))
	defer srv.Close()

	_, err := NewHTTP(srv.URL, "k", DefaultModel).Chat(context.Background(), nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 429 {
		t.Fatalf("429 를 APIError 로 돌려줘야 함: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("재시도하면 안 된다: %d 번 호출", hits.Load())
	}
}

func TestHTTPBadResponses(t *testing.T) {
	cases := map[string]string{
		"JSON 아님":       `not json`,
		"choices 비어 있음": `{"choices":[]}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) }))
			defer srv.Close()
			if _, err := NewHTTP(srv.URL, "k", DefaultModel).Chat(context.Background(), nil); err == nil {
				t.Fatal("에러여야 함")
			}
		})
	}
}

func TestHTTPContextTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release // 서버가 일부러 답하지 않는다
	}))
	defer srv.Close()
	defer close(release) // srv.Close 보다 먼저 실행돼야 서버가 끝난다

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := NewHTTP(srv.URL, "k", DefaultModel).Chat(ctx, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("시간 초과여야 함: %v", err)
	}
}

func TestNewHTTPFromEnv(t *testing.T) {
	t.Setenv("LLM_BASE_URL", "")
	t.Setenv("LLM_API_KEY", "")
	if _, err := NewHTTPFromEnv(); err == nil {
		t.Fatal("설정이 없으면 에러여야 함")
	}
	t.Setenv("LLM_BASE_URL", "http://x")
	t.Setenv("LLM_API_KEY", "k")
	l, err := NewHTTPFromEnv()
	if err != nil || l.model != DefaultModel {
		t.Fatalf("기본 모델: %v %+v", err, l)
	}
}

// 실제 서버를 단 한 번 부르는 시험. 쿼터를 아끼려고 LLM_LIVE=1 일 때만 돈다.
func TestHTTPLive(t *testing.T) {
	if os.Getenv("LLM_LIVE") != "1" {
		t.Skip("LLM_LIVE=1 일 때만 실제 서버를 호출한다")
	}
	l, err := NewHTTPFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	got, err := l.Chat(ctx, []Message{{Role: "user", Content: "한 단어로 인사해 줘."}})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("응답: %q, 토큰: %+v", got.Text, got.Usage)
}
