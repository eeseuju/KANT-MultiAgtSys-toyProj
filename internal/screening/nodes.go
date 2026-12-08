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
	"hrscreener/prompts"
)

// Deps 는 노드들이 쓰는 바깥 세상. 테스트에서는 가짜로 바꿔 끼운다.
type Deps struct {
	Llm       llm.Llm
	Source    source.Source
	Publisher publish.Publisher
}

// 허용되는 최종 판정.
var decisions = []string{"합격", "불합격", "조건부합격"}

// MainSupervisor 는 입력을 확인한다. (재심의 때 돌아오는 곳)
func MainSupervisor(ctx context.Context, s CandidateScreeningState) (CandidateScreeningState, error) {
	if s.ResumePath == "" {
		return CandidateScreeningState{}, errors.New("ResumePath 가 비어 있다")
	}
	if s.TargetRole == "" {
		return CandidateScreeningState{}, errors.New("TargetRole 이 비어 있다")
	}
	return CandidateScreeningState{}, nil
}

// CollectResume 은 이력서를 읽고 핵심 사실을 뽑는다. (서브 그래프)
func (d Deps) CollectResume(ctx context.Context, s CandidateScreeningState) (CandidateScreeningState, error) {
	text, err := d.Source.Read(ctx, s.ResumePath)
	if err != nil {
		return CandidateScreeningState{}, err
	}
	var facts map[string]any
	if err := d.askJSON(ctx, "facts", text, &facts); err != nil {
		return CandidateScreeningState{}, err
	}
	patch := CandidateScreeningState{ResumeFacts: facts}
	if name, ok := facts["name"].(string); ok {
		patch.ApplicantName = name
	}
	if years, ok := facts["years_of_exp"].(float64); ok {
		patch.YearsOfExp = int(years)
	}
	return patch, nil
}

// TechReview 는 실무 기술 리드의 평가 (HR 담당과 토론)
func (d Deps) TechReview(ctx context.Context, s CandidateScreeningState) (CandidateScreeningState, error) {
	review, err := d.review(ctx, "tech", s)
	if err != nil {
		return CandidateScreeningState{}, err
	}
	return CandidateScreeningState{
		TechReview: review,
		DebateLog:  []Message{{Speaker: "tech", Content: fmt.Sprint(review["comment"])}},
	}, nil
}

// HRReview 는 HR 담당관의 평가.
func (d Deps) HRReview(ctx context.Context, s CandidateScreeningState) (CandidateScreeningState, error) {
	review, err := d.review(ctx, "hr", s)
	if err != nil {
		return CandidateScreeningState{}, err
	}
	return CandidateScreeningState{
		HRReview:  review,
		DebateLog: []Message{{Speaker: "hr", Content: fmt.Sprint(review["comment"])}},
	}, nil
}

func (d Deps) review(ctx context.Context, prompt string, s CandidateScreeningState) (map[string]any, error) {
	text, err := d.Source.Read(ctx, s.ResumePath)
	if err != nil {
		return nil, err
	}
	facts, _ := json.Marshal(s.ResumeFacts)
	var review map[string]any
	if err := d.askJSON(ctx, prompt, "지원 직무: "+s.TargetRole+"\n추출된 사실: "+string(facts)+"\n\n이력서:\n"+text, &review); err != nil {
		return nil, err
	}
	return review, nil
}

// Consensus 는 두 평가를 보고 단일 판정과 면접 질문을 만든다. (충돌 탐지와 재심의 루프가 붙는다.)
func (d Deps) Consensus(ctx context.Context, s CandidateScreeningState) (CandidateScreeningState, error) {
	tech, _ := json.Marshal(s.TechReview)
	hr, _ := json.Marshal(s.HRReview)
	var out struct {
		IsConsensus        bool     `json:"is_consensus"`
		FinalDecision      string   `json:"final_decision"`
		ConflictReasons    []string `json:"conflict_reasons"`
		InterviewQuestions []string `json:"interview_questions"`
	}
	if err := d.askJSON(ctx, "consensus", "실무 평가: "+string(tech)+"\nHR 평가: "+string(hr), &out); err != nil {
		return CandidateScreeningState{}, err
	}
	// LLM 의 답은 믿지 않고 확인한다.
	if !contains(decisions, out.FinalDecision) {
		return CandidateScreeningState{}, fmt.Errorf("허용되지 않는 판정 %q", out.FinalDecision)
	}
	if len(out.InterviewQuestions) != 3 {
		return CandidateScreeningState{}, fmt.Errorf("면접 질문은 3개여야 한다 (받은 수: %d)", len(out.InterviewQuestions))
	}
	return CandidateScreeningState{
		IsConsensus:        out.IsConsensus,
		FinalDecision:      out.FinalDecision,
		ConflictReasons:    out.ConflictReasons,
		InterviewQuestions: out.InterviewQuestions,
	}, nil
}

// PublishNotion 은 결과를 문서로 내보낸다.
func (d Deps) PublishNotion(ctx context.Context, s CandidateScreeningState) (CandidateScreeningState, error) {
	loc, err := d.Publisher.Publish(ctx, publish.Dossier{Applicant: s.ApplicantName, Markdown: dossierMarkdown(s)})
	if err != nil {
		return CandidateScreeningState{}, err
	}
	return CandidateScreeningState{NotionURL: loc}, nil
}

func dossierMarkdown(s CandidateScreeningState) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# 심사 결과: %s (%s)\n\n", s.ApplicantName, s.TargetRole)
	fmt.Fprintf(&b, "| 항목 | 내용 |\n|---|---|\n| 최종 판정 | %s |\n| 경력 | %d년 |\n| 합의 여부 | %t |\n\n", s.FinalDecision, s.YearsOfExp, s.IsConsensus)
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

// askJSON 은 prompts/<name>.txt 를 지시문으로, user 를 질문으로 LLM 을 부르고 답의 JSON 을 out 에 넣는다.
func (d Deps) askJSON(ctx context.Context, name, user string, out any) error {
	system, err := prompts.Get(name)
	if err != nil {
		return err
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

// parseJSON 은 답에서 바깥쪽 { ... } 만 잘라 해석한다. 모델이 '''json 같은 표시를 붙여도 견딘다.
func parseJSON(text string, out any) error {
	start, end := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if start < 0 || end < start {
		return errors.New("JSON 객체가 없다")
	}
	return json.Unmarshal([]byte(text[start:end+1]), out)
}
