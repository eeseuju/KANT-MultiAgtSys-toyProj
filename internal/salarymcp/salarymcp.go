// [서비스] Package salarymcp 는 사내 연봉 밴드를 알려 주는 MCP 서버다. 밴드 표는 이 파일 안의 고정 값이다. (가상의 숫자)
package salarymcp

import (
	"context"
	"fmt"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ToolName 은 서버가 내놓는 도구 이름이다. 클라이언트도 이 상수를 쓴다.
const ToolName = "check_salary_band"

// 판정 값. 클라이언트와 서버가 같은 글자를 쓰도록 상수로 둔다.
const (
	VerdictBelow  = "밴드 미만"
	VerdictWithin = "밴드 내"
	VerdictAbove  = "밴드 초과"
)

// CheckInput 은 도구가 받는 값이다. 연봉은 모두 만원 단위다.
type CheckInput struct {
	YearsOfExp          int `json:"years_of_exp" jsonschema:"경력 연차. 0 이상 60 이하의 정수"`
	DesiredSalaryManWon int `json:"desired_salary_man_won" jsonschema:"희망 연봉. 만원 단위 (6500 이면 6500만원)"`
}

// CheckOutput 은 도구가 돌려주는 값이다.
type CheckOutput struct {
	BandMinManWon int    `json:"band_min_man_won" jsonschema:"그 연차 밴드의 하한(만원)"`
	BandMaxManWon int    `json:"band_max_man_won" jsonschema:"그 연차 밴드의 상한(만원)"`
	Verdict       string `json:"verdict" jsonschema:"밴드 미만, 밴드 내, 밴드 초과 중 하나"`
	GapManWon     int    `json:"gap_man_won" jsonschema:"밴드를 벗어난 만큼(만원). 밴드 내이면 0"`
}

type band struct {
	minYears, maxYears int // 연차 범위(양 끝 포함)
	min, max           int // 연봉 범위(만원)
}

var bands = []band{
	{0, 2, 3000, 4200},
	{3, 5, 4200, 6000},
	{6, 9, 5500, 8000},
	{10, 60, 7500, 11000},
}

// Evaluate 는 연차와 희망 연봉을 밴드와 비교한다. 네트워크와 무관한 순수 함수다.
func Evaluate(in CheckInput) (CheckOutput, error) {
	if in.YearsOfExp < 0 || in.YearsOfExp > 60 {
		return CheckOutput{}, fmt.Errorf("years_of_exp 는 0 이상 60 이하여야 한다 (받은 값: %d)", in.YearsOfExp)
	}
	if in.DesiredSalaryManWon <= 0 {
		return CheckOutput{}, fmt.Errorf("desired_salary_man_won 은 0 보다 커야 한다 (받은 값: %d)", in.DesiredSalaryManWon)
	}
	for _, b := range bands {
		if in.YearsOfExp < b.minYears || in.YearsOfExp > b.maxYears {
			continue
		}
		out := CheckOutput{BandMinManWon: b.min, BandMaxManWon: b.max, Verdict: VerdictWithin}
		switch {
		case in.DesiredSalaryManWon > b.max:
			out.Verdict, out.GapManWon = VerdictAbove, in.DesiredSalaryManWon-b.max
		case in.DesiredSalaryManWon < b.min:
			out.Verdict, out.GapManWon = VerdictBelow, b.min-in.DesiredSalaryManWon
		}
		return out, nil
	}
	return CheckOutput{}, fmt.Errorf("연차 %d 에 맞는 밴드가 없다", in.YearsOfExp) // 표가 0~60 을 덮으므로 일어나지 않는다
}

func check(ctx context.Context, req *mcp.CallToolRequest, in CheckInput) (*mcp.CallToolResult, CheckOutput, error) {
	out, err := Evaluate(in)
	return nil, out, err // 에러를 돌려주면 SDK 가 "도구 오류" 결과(IsError)로 바꿔 준다
}

// NewServer 는 도구 하나(check_salary_band)를 가진 MCP 서버를 만든다.
func NewServer() *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "salary-mcp", Version: "v0.1.0"}, nil)
	mcp.AddTool(s, &mcp.Tool{
		Name:        ToolName,
		Description: "경력 연차와 희망 연봉(만원)을 사내 연봉 밴드와 비교해 밴드 미만/내/초과를 알려 준다",
	}, check)
	return s
}

// NewHandler 는 서버를 Streamable HTTP 로 내보내는 http.Handler 를 만든다.
func NewHandler(s *mcp.Server) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil)
}
