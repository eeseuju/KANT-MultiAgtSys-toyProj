package screening

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"hrscreener/internal/engine"
	"hrscreener/internal/llm"
	"hrscreener/internal/publish"
	"hrscreener/internal/source"
)

const (
	factsReply     = `{"name":"김하늘","years_of_exp":5,"desired_salary_man_won":6500,"education":"학사","job_changes":2,"skills":["Go"]}`
	techReply      = `{"score":4,"comment":"Go 서비스 운영 경험이 탄탄함","concerns":[]}`
	hrReply        = `{"score":2,"comment":"희망 연봉이 높고 이직이 잦음","concerns":["연봉","이직"]}`
	consensusReply = "```json\n" + `{"is_consensus":true,"final_decision":"조건부합격","conflict_reasons":["기술은 우수하나 희망 연봉 초과"],"interview_questions":["q1","q2","q3"]}` + "\n```"
)

func newDeps(t *testing.T, replies ...string) (Deps, *llm.Mock, string) {
	t.Helper()
	m := llm.NewMock(replies...)
	out := t.TempDir()
	return Deps{
		Llm:       m,
		Source:    source.Local{Root: "../../testdata/resumes"},
		Publisher: publish.File{Dir: out},
	}, m, out
}

func input() CandidateScreeningState {
	return CandidateScreeningState{ResumePath: "sample.txt", TargetRole: "백엔드 개발자"}
}

func TestFullGraphWithMock(t *testing.T) {
	d, m, out := newDeps(t, factsReply, techReply, hrReply, consensusReply)
	saver := engine.NewMemorySaver()
	c, err := NewGraph(d).Compile(saver)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Invoke(context.Background(), "t1", input())
	if err != nil {
		t.Fatal(err)
	}

	if got.ApplicantName != "김하늘" || got.YearsOfExp != 5 || got.FinalDecision != "조건부합격" || !got.IsConsensus {
		t.Fatalf("최종 상태: %+v", got)
	}
	if got.TechReview["score"] != 4.0 || got.HRReview["score"] != 2.0 {
		t.Fatalf("평가: %+v %+v", got.TechReview, got.HRReview)
	}
	if !slices.Equal(got.InterviewQuestions, []string{"q1", "q2", "q3"}) || len(got.DebateLog) != 2 {
		t.Fatalf("질문/토론: %+v", got)
	}
	if got.ResumePath != "sample.txt" || got.TargetRole != "백엔드 개발자" {
		t.Fatalf("입력이 사라졌다: %+v", got)
	}

	// 발행된 파일
	want := filepath.Join(out, "김하늘.md")
	if got.NotionURL != want {
		t.Fatalf("NotionURL = %q, 기대 %q", got.NotionURL, want)
	}
	md, err := os.ReadFile(want)
	if err != nil || !strings.Contains(string(md), "조건부합격") || !strings.Contains(string(md), "1. q1") {
		t.Fatalf("발행 문서: %v\n%s", err, md)
	}

	// 노드 6개 = 체크포인트 6개, LLM 은 4번
	cps, _ := saver.List(context.Background(), "t1")
	if len(cps) != 6 || cps[5].Status != engine.StatusDone {
		t.Fatalf("체크포인트 %d개: %+v", len(cps), cps)
	}
	if len(m.Calls()) != 4 {
		t.Fatalf("LLM 호출 수: %d", len(m.Calls()))
	}
	// 이력서 원문이 질문에 들어갔는지(첫 호출의 user 메시지)
	if !strings.Contains(m.Calls()[0][1].Content, "김하늘") {
		t.Fatalf("이력서가 LLM 에 전달되지 않았다: %q", m.Calls()[0][1].Content)
	}
}

func TestGraphFailures(t *testing.T) {
	cases := []struct {
		name    string
		replies []string
		input   CandidateScreeningState
		failAt  string
	}{
		{"JSON 아님", []string{"죄송합니다"}, input(), NodeCollect},
		{"허용되지 않는 판정", []string{factsReply, techReply, hrReply, `{"is_consensus":true,"final_decision":"보류","interview_questions":["a","b","c"]}`}, input(), NodeConsensus},
		{"질문이 3개 아님", []string{factsReply, techReply, hrReply, `{"is_consensus":true,"final_decision":"합격","interview_questions":["a"]}`}, input(), NodeConsensus},
		{"LLM 답이 모자람", []string{factsReply}, input(), NodeTech},
		{"경로 없음", nil, CandidateScreeningState{TargetRole: "x"}, NodeSupervisor},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, _, _ := newDeps(t, tc.replies...)
			saver := engine.NewMemorySaver()
			c, _ := NewGraph(d).Compile(saver)
			_, err := c.Invoke(context.Background(), "t", tc.input)
			if err == nil || !strings.Contains(err.Error(), tc.failAt) {
				t.Fatalf("에러에 노드 %q 가 들어 있어야 함: %v", tc.failAt, err)
			}
			cps, _ := saver.List(context.Background(), "t")
			last := cps[len(cps)-1]
			if last.Status != engine.StatusFailed || last.NextNode != tc.failAt {
				t.Fatalf("실패 체크포인트: %+v", last)
			}
		})
	}
}

func TestMockExhaustedIsReported(t *testing.T) {
	d, _, _ := newDeps(t, factsReply)
	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	_, err := c.Invoke(context.Background(), "t", input())
	if !errors.Is(err, llm.ErrMockExhausted) {
		t.Fatalf("원인 에러가 이어져야 함: %v", err)
	}
}

func TestParseJSON(t *testing.T) {
	cases := map[string]bool{
		`{"a":1}`:                 true,
		"```json\n{\"a\":1}\n```": true,
		"결과입니다: {\"a\":1} 끝":      true,
		"JSON 이 없다":               false,
		`{"a":`:                   false,
		`} {`:                     false,
	}
	for in, ok := range cases {
		var out map[string]any
		if err := parseJSON(in, &out); (err == nil) != ok {
			t.Errorf("parseJSON(%q): err=%v, 성공 기대=%t", in, err, ok)
		}
	}
}

// 진짜 LLM 으로 전체 그래프를 한 번 돌린다. LLM 호출 4번을 쓰므로 LLM_LIVE=1 일 때만 돈다.
func TestFullGraphLive(t *testing.T) {
	if os.Getenv("LLM_LIVE") != "1" {
		t.Skip("LLM_LIVE=1 일 때만 실제 서버를 호출한다")
	}
	l, err := llm.NewHTTPFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	d, _, _ := newDeps(t)
	d.Llm = l
	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	got, err := c.Invoke(context.Background(), "live", input())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("판정: %s, 합의: %t, 질문 %d개, 문서: %s", got.FinalDecision, got.IsConsensus, len(got.InterviewQuestions), got.NotionURL)
}
