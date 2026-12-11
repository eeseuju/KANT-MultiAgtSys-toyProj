// [도메인] Package screening 은 채용 서류 심사 그래프(상태, 노드, 연결)를 담는다.
package screening

import "hrscreener/internal/engine"

// Message 는 심사위원 토론에서 오간 메세지 하나.
type Message struct {
	Speaker string `json:"speaker"`
	Content string `json:"content"`
}

// CandidateScreeningState 는 심사 흐름 전체가 들고 다니는 상태.
type CandidateScreeningState struct {
	ThreadID       string `json:"thread_id"` // 접수 ID. Invoke 의 threadID 와 같은 값을 넣는다. 이름 대신 심사 한 건을 가리킨다.
	ApplicantName  string `json:"applicant_name"`
	TargetRole     string `json:"target_role"`
	YearsOfExp     int    `json:"years_of_exp"`
	ResumePath     string `json:"resume_path"`
	SkipSalary     bool   `json:"skip_salary"`     // 담당자가 연봉 검사를 끈 접수. true 면 연봉 MCP 를 부르지 않는다
	JobDescription string `json:"job_description"` // 채용 공고(JD) 본문. 접수 때의 사본이라 공고가 나중에 바뀌어도 이 심사는 그대로다. 없으면 ""

	ResumeFacts map[string]any `json:"resume_facts"`
	TechReview  map[string]any `json:"tech_review"`
	HRReview    map[string]any `json:"hr_review"`

	ConflictReasons []string  `json:"conflict_reasons"` // 이어붙이기
	DebateLog       []Message `json:"debate_log"`       // 이어붙이기

	IsConsensus            bool     `json:"is_consensus"`
	ReconciliationAttempts int      `json:"reconciliation_attempts"`
	ReviewFeedback         string   `json:"review_feedback"`
	FinalDecision          string   `json:"final_decision"` // 합격, 불합격, 조건부합격
	InterviewQuestions     []string `json:"interview_questions"`
	NotionURL              string   `json:"notion_url"`
}

// Merge 는 현재 상태에 노드가 돌려준 변경분(patch)을 합쳐 새 상태를 만든다.
// 변경분의 제로 값(0, "", false, nil)은 "바꾸지 않음"이다.
// 상태에 필드를 추가하면 여기에도 한 줄을 추가해야 한다. (빠뜨리면 그 필드는 영영 안 바뀐다.)
func Merge(cur, patch CandidateScreeningState) CandidateScreeningState {
	return CandidateScreeningState{
		ThreadID:       engine.ReplaceNonZero(cur.ThreadID, patch.ThreadID),
		ApplicantName:  engine.ReplaceNonZero(cur.ApplicantName, patch.ApplicantName),
		TargetRole:     engine.ReplaceNonZero(cur.TargetRole, patch.TargetRole),
		YearsOfExp:     engine.ReplaceNonZero(cur.YearsOfExp, patch.YearsOfExp),
		ResumePath:     engine.ReplaceNonZero(cur.ResumePath, patch.ResumePath),
		JobDescription: engine.ReplaceNonZero(cur.JobDescription, patch.JobDescription),
		SkipSalary:     engine.ReplaceNonZero(cur.SkipSalary, patch.SkipSalary),

		ResumeFacts: engine.MergeMaps(cur.ResumeFacts, patch.ResumeFacts),
		TechReview:  engine.MergeMaps(cur.TechReview, patch.TechReview),
		HRReview:    engine.MergeMaps(cur.HRReview, patch.HRReview),

		ConflictReasons: engine.Append(cur.ConflictReasons, patch.ConflictReasons),
		DebateLog:       engine.Append(cur.DebateLog, patch.DebateLog),

		IsConsensus:            engine.ReplaceNonZero(cur.IsConsensus, patch.IsConsensus),
		ReconciliationAttempts: engine.ReplaceNonZero(cur.ReconciliationAttempts, patch.ReconciliationAttempts),
		ReviewFeedback:         engine.ReplaceNonZero(cur.ReviewFeedback, patch.ReviewFeedback),
		FinalDecision:          engine.ReplaceNonZero(cur.FinalDecision, patch.FinalDecision),
		InterviewQuestions:     engine.ReplaceNonEmpty(cur.InterviewQuestions, patch.InterviewQuestions),
		NotionURL:              engine.ReplaceNonZero(cur.NotionURL, patch.NotionURL),
	}
}
