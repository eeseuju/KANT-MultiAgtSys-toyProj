package salarymcp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestEvaluate(t *testing.T) {
	tests := []struct {
		name         string
		years        int
		desired      int
		wantVerdict  string
		wantMin      int
		wantMax      int
		wantGap      int
		wantErrorMsg bool
	}{
		{"밴드 안", 4, 5000, VerdictWithin, 4200, 6000, 0, false},
		{"상한 딱 맞음은 안", 4, 6000, VerdictWithin, 4200, 6000, 0, false},
		{"하한 딱 맞음은 안", 4, 4200, VerdictWithin, 4200, 6000, 0, false},
		{"상한 초과", 5, 6500, VerdictAbove, 4200, 6000, 500, false},
		{"하한 미만", 5, 4000, VerdictBelow, 4200, 6000, 200, false},
		{"연차 0", 0, 3500, VerdictWithin, 3000, 4200, 0, false},
		{"연차 2 는 첫 밴드", 2, 4300, VerdictAbove, 3000, 4200, 100, false},
		{"연차 3 은 둘째 밴드", 3, 4300, VerdictWithin, 4200, 6000, 0, false},
		{"연차 6 은 셋째 밴드", 6, 5000, VerdictBelow, 5500, 8000, 500, false},
		{"연차 9 는 셋째 밴드", 9, 8100, VerdictAbove, 5500, 8000, 100, false},
		{"연차 10 은 넷째 밴드", 10, 9000, VerdictWithin, 7500, 11000, 0, false},
		{"연차 60", 60, 12000, VerdictAbove, 7500, 11000, 1000, false},
		{"연차 음수", -1, 5000, "", 0, 0, 0, true},
		{"연차 61", 61, 5000, "", 0, 0, 0, true},
		{"희망 연봉 0", 5, 0, "", 0, 0, 0, true},
		{"희망 연봉 음수", 5, -10, "", 0, 0, 0, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Evaluate(CheckInput{YearsOfExp: tc.years, DesiredSalaryManWon: tc.desired})
			if tc.wantErrorMsg {
				if err == nil {
					t.Fatalf("에러가 나야 한다: %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := CheckOutput{BandMinManWon: tc.wantMin, BandMaxManWon: tc.wantMax, Verdict: tc.wantVerdict, GapManWon: tc.wantGap}
			if got != want {
				t.Fatalf("결과 %+v, 기대 %+v", got, want)
			}
		})
	}
}

// 표가 0~60 연차를 빈틈과 겹침 없이 덮는지 본다.
func TestBandsCoverAllYears(t *testing.T) {
	for y := 0; y <= 60; y++ {
		n := 0
		for _, b := range bands {
			if y >= b.minYears && y <= b.maxYears {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("연차 %d 에 맞는 밴드가 %d 개", y, n)
		}
	}
}

func TestToolOverStreamableHTTP(t *testing.T) {
	ts := httptest.NewServer(NewHandler(NewServer()))
	defer ts.Close()

	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0.1.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ts.URL}, nil)
	if err != nil {
		t.Fatalf("연결 실패: %v", err)
	}
	defer session.Close()

	tools, err := session.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 1 || tools.Tools[0].Name != ToolName {
		t.Fatalf("도구 목록: %+v, %v", tools, err)
	}

	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      ToolName,
		Arguments: map[string]any{"years_of_exp": 5, "desired_salary_man_won": 6500},
	})
	if err != nil || res.IsError {
		t.Fatalf("호출: %v %+v", err, res)
	}
	// 숫자는 float64 가 아니라 json.Number 로 들어오므로, 값을 직접 비교하지 않고 구조체로 풀어서 본다.
	raw, _ := json.Marshal(res.StructuredContent)
	var out CheckOutput
	if err := json.Unmarshal(raw, &out); err != nil || out != (CheckOutput{BandMinManWon: 4200, BandMaxManWon: 6000, Verdict: VerdictAbove, GapManWon: 500}) {
		t.Fatalf("결과: %s (%v)", raw, err)
	}

	// 잘못된 입력은 프로토콜 에러가 아니라 "도구 오류 결과"로 온다.
	res, err = session.CallTool(ctx, &mcp.CallToolParams{
		Name:      ToolName,
		Arguments: map[string]any{"years_of_exp": -1, "desired_salary_man_won": 6500},
	})
	if err != nil || !res.IsError {
		t.Fatalf("도구 오류 결과여야 한다: err=%v res=%+v", err, res)
	}
}
