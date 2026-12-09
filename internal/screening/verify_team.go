package screening

import (
	"context"
	"errors"
	"fmt"

	"hrscreener/internal/engine"
)

// SalaryChecker 는 연차와 희망 연봉(만원)으로 사내 연봉 밴드와 비교한 결과를 돌려준다. 초안이며 U10 에서 MCP 도구로 확정된다.
type SalaryChecker interface {
	Check(ctx context.Context, yearsOfExp, desiredSalaryManWon int) (string, error)
}

type NoSalaryChecker struct{}

func (NoSalaryChecker) Check(ctx context.Context, yearsOfExp, desiredSalaryManWon int) (string, error) {
	return "미확인: 연봉 조회 도구가 아직 연결되지 않음", nil
}

// VerifyState 는 서류 검증 서브팀 안쪽에서만 쓰는 형태다. 바깥 상태(CandidateScreeningState)와 별개다.
type VerifyState struct {
	ResumePath string
	Text       string
	Facts      map[string]any
}

func mergeVerify(cur, patch VerifyState) VerifyState {
	return VerifyState{
		ResumePath: engine.ReplaceNonZero(cur.ResumePath, patch.ResumePath),
		Text:       engine.ReplaceNonZero(cur.Text, patch.Text),
		Facts:      engine.MergeMaps(cur.Facts, patch.Facts),
	}
}

// 서브팀 안쪽 노드 이름들.
const (
	subSupervisor = "sub_supervisor"
	subRead       = "read_resume"
	subExtract    = "extract_facts"
	subSalary     = "check_salary"
)

// verifyGraph 는 서류 검증 서브팀의 안쪽 그래프다.
// sub_supervisor → read_resume → extract_facts → check_salary → END
func (d Deps) verifyGraph() *engine.Graph[VerifyState] {
	g := engine.NewGraph[VerifyState]()
	g.AddNode(subSupervisor, func(ctx context.Context, s VerifyState) (VerifyState, error) {
		if s.ResumePath == "" {
			return VerifyState{}, errors.New("ResumePath 가 비어 있다")
		}
		return VerifyState{}, nil
	})
	g.AddNode(subRead, d.readResume)
	g.AddNode(subExtract, d.extractFacts)
	g.AddNode(subSalary, d.checkSalary)

	g.AddEdge(subSupervisor, subRead)
	g.AddEdge(subRead, subExtract)
	g.AddEdge(subExtract, subSalary)
	g.AddEdge(subSalary, engine.End)

	g.SetEntry(subSupervisor)
	g.SetMerge(mergeVerify)
	return g
}

func (d Deps) readResume(ctx context.Context, s VerifyState) (VerifyState, error) {
	text, err := d.Source.Read(ctx, s.ResumePath)
	if err != nil {
		return VerifyState{}, err
	}
	return VerifyState{Text: text}, nil
}

func (d Deps) extractFacts(ctx context.Context, s VerifyState) (VerifyState, error) {
	var facts map[string]any
	if err := d.askJSON(ctx, "facts", nil, s.Text, &facts); err != nil {
		return VerifyState{}, err
	}
	return VerifyState{Facts: facts}, nil
}

func (d Deps) checkSalary(ctx context.Context, s VerifyState) (VerifyState, error) {
	years, _ := s.Facts["years_of_exp"].(float64)
	desired, _ := s.Facts["desired_salary_man_won"].(float64)
	verdict := "미확인: 연차 또는 희망 연봉 정보가 없음"
	if years > 0 && desired > 0 {
		v, err := d.Salary.Check(ctx, int(years), int(desired))
		if err != nil {
			return VerifyState{}, fmt.Errorf("연봉 조회: %w", err)
		}
		verdict = v
	}
	return VerifyState{Facts: map[string]any{"salary_check": verdict}}, nil
}

// verifyToInner 와 verifyToPatch 는 바깥 상태와 서브팀 상태를 오간다.
func verifyToInner(s CandidateScreeningState) VerifyState {
	return VerifyState{ResumePath: s.ResumePath}
}

func verifyToPatch(v VerifyState) CandidateScreeningState {
	patch := CandidateScreeningState{ResumeFacts: v.Facts}
	if name, ok := v.Facts["name"].(string); ok {
		patch.ApplicantName = name
	}
	if years, ok := v.Facts["years_of_exp"].(float64); ok {
		patch.YearsOfExp = int(years)
	}
	return patch
}
