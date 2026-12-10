package screening

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// maxReconciliations 는 합의에 실패한 판단이 이만큼 쌓이면 더 돌지 않고 결과를 내보내는 한도다.
// 2 면 토론은 처음 한 번과 재심의 한 번, 모두 두 번까지 돈다.
const maxReconciliations = 2

// Consensus 는 두 평가를 보고 단일 판정과 면접 질문을 만든다.
// 합의에 이르지 못하면 실패 횟수를 1 올리고, 충돌 사유를 다음 토론에 줄 쟁점(ReviewFeedback)으로 남긴다.
func (d Deps) Consensus(ctx context.Context, s CandidateScreeningState) (CandidateScreeningState, error) {
	facts, _ := json.Marshal(s.ResumeFacts)
	tech, _ := json.Marshal(s.TechReview)
	hr, _ := json.Marshal(s.HRReview)

	attempt := s.ReconciliationAttempts + 1 // 이번이 몇 번째 판단인가
	user := ""
	if s.JobDescription != "" {
		user = "채용 공고(JD):\n" + s.JobDescription + "\n\n"
	}
	user += "추출된 사실: " + string(facts) + "\n실무 평가: " + string(tech) + "\nHR 평가: " + string(hr)
	if attempt >= maxReconciliations {
		user += "\n\n이번이 마지막 판단입니다. 의견이 갈리더라도 두 평가의 점수와 필수 요건 충족 여부로 합격 또는 불합격을 정해 단일 판정을 내리세요. 조건부합격은 이력서만으로 필수 요건을 판단할 수 없을 때만 쓰세요."
	}

	var out struct {
		IsConsensus        bool     `json:"is_consensus"`
		FinalDecision      string   `json:"final_decision"`
		ConflictReasons    []string `json:"conflict_reasons"`
		InterviewQuestions []string `json:"interview_questions"`
	}
	if err := d.askJSON(ctx, "consensus", map[string]string{"role": s.TargetRole}, user, &out); err != nil {
		return CandidateScreeningState{}, err
	}

	// LLM 의 답은 믿지 않고 확인한다.
	if !contains(decisions, out.FinalDecision) {
		return CandidateScreeningState{}, fmt.Errorf("허용되지 않는 판정 %q", out.FinalDecision)
	}
	if len(out.InterviewQuestions) != 3 {
		return CandidateScreeningState{}, fmt.Errorf("면접 질문은 3개여야 한다 (받은 수: %d)", len(out.InterviewQuestions))
	}

	patch := CandidateScreeningState{
		IsConsensus:        out.IsConsensus,
		FinalDecision:      out.FinalDecision,
		ConflictReasons:    out.ConflictReasons,
		InterviewQuestions: out.InterviewQuestions,
	}
	if !out.IsConsensus {
		patch.ReconciliationAttempts = attempt
		patch.ReviewFeedback = strings.Join(out.ConflictReasons, "; ")
		if patch.ReviewFeedback == "" {
			patch.ReviewFeedback = "두 평가가 합의에 이르지 못했다"
		}
	}
	return patch, nil
}

// afterSupervisor 는 main_supervisor 다음 갈 곳을 고른다.
// 처음이면 두 팀 모두, 재심의로 돌아왔으면 서류 검증은 이미 끝났으니 토론팀만 다시 돈다.
func afterSupervisor(s CandidateScreeningState) string {
	if s.ReconciliationAttempts == 0 {
		return NodeTeams
	}
	return NodeRetry
}

// afterConsensus 는 consensus 다음 갈 곳을 고른다. 합의했거나 한도에 이르면 내보내고, 아니면 되돌아간다.
// 루프를 끝내는 조건은 전부 상태(IsConsensus, ReconciliationAttempts)에서 읽는다. 그래서 중간에 멈췄다 이어서 실행해도 같은 길로 간다.
func afterConsensus(s CandidateScreeningState) string {
	if s.IsConsensus || s.ReconciliationAttempts >= maxReconciliations {
		return NodePublish
	}
	return NodeSupervisor
}
