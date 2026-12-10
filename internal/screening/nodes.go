package screening

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"hrscreener/internal/llm"
	"hrscreener/internal/publish"
	"hrscreener/internal/source"
	"hrscreener/internal/trace"
	"hrscreener/prompts"
)

// Deps 는 노드들이 쓰는 바깥 세상. 테스트에서는 가짜로 바꿔 끼운다.
type Deps struct {
	Llm       llm.Llm
	Source    source.Source
	Publisher publish.Publisher
	Salary    SalaryChecker
	Prompts   prompts.Source

	DebateRounds int // 토론 라운드 수. 0 이면 기본값(2)
}

// 허용되는 최종 판정.
var decisions = []string{"합격", "불합격", "조건부합격"}

// MainSupervisor 는 입력을 확인한다. (재심의 때 되돌아오는 곳이다.)
func MainSupervisor(ctx context.Context, s CandidateScreeningState) (CandidateScreeningState, error) {
	if s.ThreadID == "" {
		return CandidateScreeningState{}, errors.New("ThreadID 가 비어 있다")
	}
	if s.ResumePath == "" {
		return CandidateScreeningState{}, errors.New("ResumePath 가 비어 있다")
	}
	if s.TargetRole == "" {
		return CandidateScreeningState{}, errors.New("TargetRole 이 비어 있다")
	}
	return CandidateScreeningState{}, nil
}

// PublishNotion 은 결과를 문서로 내보낸다.
func (d Deps) PublishNotion(ctx context.Context, s CandidateScreeningState) (CandidateScreeningState, error) {
	loc, err := d.Publisher.Publish(ctx, publish.Dossier{
		ID: s.ThreadID, Applicant: s.ApplicantName, Markdown: dossierMarkdown(s),
		Role: s.TargetRole, Decision: s.FinalDecision, Years: s.YearsOfExp, Consensus: s.IsConsensus, Salary: salaryText(s),
	})
	if err != nil {
		return CandidateScreeningState{}, err
	}
	return CandidateScreeningState{NotionURL: loc}, nil
}

func salaryText(s CandidateScreeningState) string {
	if v, ok := s.ResumeFacts["salary_check"]; ok && v != nil {
		return fmt.Sprint(v)
	}
	return ""
}

func dossierMarkdown(s CandidateScreeningState) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# 심사 결과: %s (%s)\n\n", s.ApplicantName, s.TargetRole)
	fmt.Fprintf(&b, "| 항목 | 내용 |\n|---|---|\n| 심사 ID | %s |\n| 이력서 파일 | %s |\n| 최종 판정 | %s |\n| 경력 | %d년 |\n| 합의 여부 | %t |\n| 합의 실패 횟수 | %d |\n| 연봉 사전 검증 | %v |\n\n", s.ThreadID, s.ResumePath, s.FinalDecision, s.YearsOfExp, s.IsConsensus, s.ReconciliationAttempts, s.ResumeFacts["salary_check"])
	b.WriteString("## 평가 코멘트\n\n")
	for _, m := range s.DebateLog {
		fmt.Fprintf(&b, "- **%s**: %s\n", m.Speaker, m.Content)
	}
	if len(s.ConflictReasons) > 0 {
		b.WriteString("\n## 의견 충돌\n\n")
		for _, r := range s.ConflictReasons {
			fmt.Fprintf(&b, "- %s\n", r)
		}
	}
	b.WriteString("\n## 1차 면접 질문\n\n")
	for i, q := range s.InterviewQuestions {
		fmt.Fprintf(&b, "%d. %s\n", i+1, q)
	}
	return b.String()
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// askJSON 은 이름이 name 인 프롬프트(변수는 vars 로 치환)를 지시문으로, user 를 질문으로 LLM 을 부르고 답의 JSON 을 out 에 넣는다.
func (d Deps) askJSON(ctx context.Context, name string, vars map[string]string, user string, out any) error {
	ctx = trace.WithPrompt(ctx, name)
	var src prompts.Source = prompts.Local{}
	if d.Prompts != nil {
		src = d.Prompts
	}
	tmpl, err := src.Get(ctx, name)
	if err != nil {
		return err
	}
	system, err := prompts.Render(tmpl, vars)
	if err != nil {
		return fmt.Errorf("프롬프트 %s: %w", name, err)
	}
	resp, err := d.Llm.Chat(ctx, []llm.Message{{Role: "system", Content: system}, {Role: "user", Content: user}})
	if err != nil {
		return fmt.Errorf("LLM 호출(%s): %w", name, err)
	}
	if err := parseJSON(resp.Text, out); err != nil {
		return fmt.Errorf("LLM 답 해석(%s): %w", name, err)
	}
	return nil
}

// parseJSON 은 답에서 바깥쪽 { ... } 만 잘라 해석한다. 모델이 ```json 같은 표시를 붙여도 견딘다.
func parseJSON(text string, out any) error {
	start, end := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if start < 0 || end < start {
		return errors.New("JSON 객체가 없다")
	}
	return json.Unmarshal([]byte(text[start:end+1]), out)
}
