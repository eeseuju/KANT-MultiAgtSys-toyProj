// [어댑터] Package mcpclient 는 심사 그래프가 쓰는 MCP 도구들의 클라이언트 어댑터다. MCP 를 아는 코드는 이곳에만 둔다.
package mcpclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"hrscreener/internal/salarymcp"
	"hrscreener/internal/trace"
)

const defaultTimeout = 10 * time.Second

// Salary 는 연봉 밴드 MCP 서버를 부르는 어댑터다. screening.SalaryChecker 를 만족한다.
// 호출할 때마다 연결하고 끝나면 닫는다. 가장 단순한 방식이라 호출이 잦아지면 연결을 재사용하도록 바꾼다.
type Salary struct {
	Endpoint string        // 예: http://127.0.0.1:8081/mcp
	Timeout  time.Duration // 연결과 호출 한 번의 제한 시간. 0 이면 10초
}

func NewSalary(endpoint string) *Salary { return &Salary{Endpoint: endpoint} }

// Check 는 연차와 희망 연봉(만원)을 밴드와 비교하고 한 문장으로 돌려준다.
func (s *Salary) Check(ctx context.Context, yearsOfExp, desiredSalaryManWon int) (result string, err error) {
	ctx, span := trace.Start(ctx, "tool", salarymcp.ToolName) // 도구 호출 추적은 어댑터 한 곳에서만 한다
	defer func() { span.End(err) }()
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	client := mcp.NewClient(&mcp.Implementation{Name: "hrscreener", Version: "v0.1.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: s.Endpoint,
		// ctx 만으로는 서버가 첫 인사(initialize)에 답하지 않을 때 약 5초를 더 붙잡힌다. HTTP 요청 자체에 제한을 건다.
		HTTPClient: &http.Client{Timeout: timeout},
	}, nil)
	if err != nil {
		return "", fmt.Errorf("연봉 MCP 연결 실패: %w", err)
	}
	defer session.Close()

	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      salarymcp.ToolName,
		Arguments: salarymcp.CheckInput{YearsOfExp: yearsOfExp, DesiredSalaryManWon: desiredSalaryManWon},
	})
	if err != nil {
		return "", fmt.Errorf("연봉 MCP 호출 실패: %w", err)
	}
	if res.IsError {
		return "", fmt.Errorf("연봉 MCP 도구 오류: %s", textOf(res.Content))
	}
	// 숫자가 json.Number 로 들어오므로 맵으로 읽지 않고 한 번 직렬화해서 구조체로 푼다.
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		return "", fmt.Errorf("연봉 MCP 결과 해석 실패: %w", err)
	}
	var out salarymcp.CheckOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("연봉 MCP 결과 해석 실패: %w", err)
	}
	return describe(out, yearsOfExp, desiredSalaryManWon)
}

// describe 는 구조화된 결과를 사람이 읽는 한 문장으로 만든다. 모르는 판정은 에러로 알린다.
func describe(out salarymcp.CheckOutput, years, desired int) (string, error) {
	head := fmt.Sprintf("%s: 희망 %d만원, %d년차 밴드 %d~%d만원", out.Verdict, desired, years, out.BandMinManWon, out.BandMaxManWon)
	switch out.Verdict {
	case salarymcp.VerdictWithin:
		return head, nil
	case salarymcp.VerdictAbove:
		return fmt.Sprintf("%s (상한보다 %d만원 높다)", head, out.GapManWon), nil
	case salarymcp.VerdictBelow:
		return fmt.Sprintf("%s (하한보다 %d만원 낮다)", head, out.GapManWon), nil
	}
	return "", fmt.Errorf("연봉 MCP 가 알 수 없는 판정을 돌려줬다: %q", out.Verdict)
}

func textOf(content []mcp.Content) string {
	var parts []string
	for _, c := range content {
		if t, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, t.Text)
		}
	}
	return strings.Join(parts, " ")
}
