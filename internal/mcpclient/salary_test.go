package mcpclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"hrscreener/internal/salarymcp"
	"hrscreener/internal/screening"
)

var _ screening.SalaryChecker = (*Salary)(nil) // 컴파일 때 계약을 확인한다

func newServer(t *testing.T) *Salary {
	t.Helper()
	ts := httptest.NewServer(salarymcp.NewHandler(salarymcp.NewServer()))
	t.Cleanup(ts.Close)
	return NewSalary(ts.URL)
}

func TestCheckVerdicts(t *testing.T) {
	s := newServer(t)
	tests := []struct {
		years, desired int
		want           []string
	}{
		{5, 5000, []string{"밴드 내", "희망 5000만원", "5년차 밴드 4200~6000만원"}},
		{5, 6500, []string{"밴드 초과", "상한보다 500만원 높다"}},
		{5, 4000, []string{"밴드 미만", "하한보다 200만원 낮다"}},
	}
	for _, tc := range tests {
		got, err := s.Check(context.Background(), tc.years, tc.desired)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range tc.want {
			if !strings.Contains(got, w) {
				t.Errorf("%d년차 %d만원: %q 에 %q 가 없다", tc.years, tc.desired, got, w)
			}
		}
	}
}

func TestCheckToolErrorIsReported(t *testing.T) {
	s := newServer(t)
	_, err := s.Check(context.Background(), -1, 5000)
	if err == nil || !strings.Contains(err.Error(), "도구 오류") || !strings.Contains(err.Error(), "years_of_exp") {
		t.Fatalf("도구 오류가 알려져야 한다: %v", err)
	}
}

func TestCheckServerDown(t *testing.T) {
	ts := httptest.NewServer(http.NotFoundHandler())
	endpoint := ts.URL
	ts.Close() // 서버를 내린다
	start := time.Now()
	_, err := NewSalary(endpoint).Check(context.Background(), 5, 5000)
	if err == nil || !strings.Contains(err.Error(), "연결 실패") {
		t.Fatalf("연결 실패가 알려져야 한다: %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("서버가 없을 때 너무 오래 걸렸다")
	}
}

// 요청을 받고도 응답하지 않는 서버. 테스트가 끝나면 풀어 준다. (안 그러면 ts.Close 가 요청이 끝나기를 기다리며 멈춘다)
func hangingServer(t *testing.T, h http.Handler) string {
	t.Helper()
	release := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h != nil {
			h.ServeHTTP(w, r)
			return
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(func() {
		close(release)
		ts.Close()
	})
	return ts.URL
}

// 첫 인사(initialize)에 답하지 않는 서버: 제한 시간 안에 에러로 끝나야 한다.
func TestCheckTimeoutOnConnect(t *testing.T) {
	s := &Salary{Endpoint: hangingServer(t, nil), Timeout: 200 * time.Millisecond}
	start := time.Now()
	_, err := s.Check(context.Background(), 5, 5000)
	if err == nil {
		t.Fatal("시간 초과 에러가 나야 한다")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("제한 시간(200ms)을 크게 넘겼다: %v", d)
	}
}

// 연결은 되는데 도구 호출이 끝나지 않는 서버도 제한 시간 안에 끝나야 한다.
func TestCheckTimeoutOnCall(t *testing.T) {
	release := make(chan struct{})
	srv := mcp.NewServer(&mcp.Implementation{Name: "slow", Version: "v0.1.0"}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: salarymcp.ToolName, Description: "응답이 없는 도구"},
		func(ctx context.Context, req *mcp.CallToolRequest, in salarymcp.CheckInput) (*mcp.CallToolResult, salarymcp.CheckOutput, error) {
			select {
			case <-release:
			case <-ctx.Done():
			}
			return nil, salarymcp.CheckOutput{}, nil
		})
	ts := httptest.NewServer(salarymcp.NewHandler(srv))
	t.Cleanup(func() {
		close(release)
		ts.Close()
	})

	s := &Salary{Endpoint: ts.URL, Timeout: 300 * time.Millisecond}
	start := time.Now()
	_, err := s.Check(context.Background(), 5, 5000)
	if err == nil {
		t.Fatal("시간 초과 에러가 나야 한다")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("제한 시간(300ms)을 크게 넘겼다: %v", d)
	}
}

func TestDescribeUnknownVerdict(t *testing.T) {
	if _, err := describe(salarymcp.CheckOutput{Verdict: "보류"}, 5, 5000); err == nil {
		t.Fatal("모르는 판정은 에러여야 한다")
	}
}
