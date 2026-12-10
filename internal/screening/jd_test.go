package screening

import (
	"strings"
	"testing"

	"hrscreener/internal/engine"
)

const jdText = "필수: Go 3년 이상, 장애 대응 경험. 우대: Kubernetes."

func TestJobDescriptionReachesReviewersNotExtractor(t *testing.T) {
	d, r, _ := newDeps(t, loopQueues(noConsensusReply, consensusReply)) // 재심의까지 한 바퀴 돈다
	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	in := input()
	in.JobDescription = jdText
	if _, err := c.Invoke(timeoutCtx(t), "jd1", in); err != nil {
		t.Fatal(err)
	}
	// 토론 4번씩(재심의 포함)과 합의 2번 모두에 공고가 간다
	for _, role := range []string{"실무 기술 리드", "HR 담당관", "심사 합의 담당자"} {
		if len(r.inputs[role]) == 0 {
			t.Fatalf("%s 호출이 없다", role)
		}
		for i, got := range r.inputs[role] {
			if !strings.Contains(got, "채용 공고(JD)") || !strings.Contains(got, jdText) {
				t.Errorf("%s %d번째 입력에 공고가 없다: %.80q", role, i, got)
			}
		}
	}
	// 사실 추출은 이력서만 본다. 공고를 보면 공고에 맞춰 사실을 고를 수 있다.
	for _, got := range r.inputs["서류 검증 담당자"] {
		if strings.Contains(got, "채용 공고") || strings.Contains(got, jdText) {
			t.Errorf("사실 추출에 공고가 갔다: %.80q", got)
		}
	}
}

func TestNoJobDescriptionLeavesInputsUnchanged(t *testing.T) {
	d, r, _ := newDeps(t, fullQueues())
	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	if _, err := c.Invoke(timeoutCtx(t), "jd2", input()); err != nil {
		t.Fatal(err)
	}
	for role, inputs := range r.inputs {
		for _, got := range inputs {
			if strings.Contains(got, "채용 공고") {
				t.Errorf("%s 입력에 공고 표시가 있다: %.80q", role, got)
			}
		}
	}
}

func TestJobDescriptionMerge(t *testing.T) {
	cur := CandidateScreeningState{JobDescription: jdText}
	if got := Merge(cur, CandidateScreeningState{}).JobDescription; got != jdText {
		t.Errorf("변경분이 비어 있으면 그대로여야 한다: %q", got)
	}
	if got := Merge(cur, CandidateScreeningState{JobDescription: "새 공고"}).JobDescription; got != "새 공고" {
		t.Errorf("변경분이 있으면 바뀐다: %q", got)
	}
}
