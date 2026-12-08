package screening

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"hrscreener/internal/engine"
)

func TestMergeAppendsLists(t *testing.T) {
	cur := CandidateScreeningState{ConflictReasons: []string{"연봉 초과"}}
	got := Merge(cur, CandidateScreeningState{
		ConflictReasons: []string{"잦은 이직"},
		DebateLog:       []Message{{Speaker: "tech", Content: "기술 우수"}},
	})
	if !slices.Equal(got.ConflictReasons, []string{"연봉 초과", "잦은 이직"}) || len(got.DebateLog) != 1 {
		t.Fatalf("이어 붙인 결과: %+v", got)
	}
	if len(cur.ConflictReasons) != 1 {
		t.Fatalf("원본이 바뀌었다: %+v", cur.ConflictReasons)
	}
}

func TestMergeZeroPatchKeepsCurrent(t *testing.T) {
	cur := CandidateScreeningState{
		ApplicantName: "김철수", YearsOfExp: 5, IsConsensus: true,
		ResumeFacts:        map[string]any{"학력": "학사"},
		InterviewQuestions: []string{"q1", "q2", "q3"},
	}
	got := Merge(cur, CandidateScreeningState{})
	if got.ApplicantName != "김철수" || got.YearsOfExp != 5 || !got.IsConsensus ||
		got.ResumeFacts["학력"] != "학사" || len(got.InterviewQuestions) != 3 {
		t.Fatalf("빈 변경분이 상태를 바꿨다: %+v", got)
	}
}

func TestMergeMapsCombine(t *testing.T) {
	cur := CandidateScreeningState{ResumeFacts: map[string]any{"학력": "학사", "경력": 3}}
	got := Merge(cur, CandidateScreeningState{ResumeFacts: map[string]any{"경력": 5, "희망연봉": 6000}})
	if got.ResumeFacts["학력"] != "학사" || got.ResumeFacts["경력"] != 5 || got.ResumeFacts["희망연봉"] != 6000 {
		t.Fatalf("맵 합치기: %+v", got.ResumeFacts)
	}
	if cur.ResumeFacts["경력"] != 3 {
		t.Fatalf("원본 맵이 바뀌었다: %+v", cur.ResumeFacts)
	}
}

// 모든 필드가 Merge 에 연결돼 있는지 확인한다. 필드를 추가하고 Merge 를 고치지 않으면 여기서 걸린다.
func TestMergeCoversAllFields(t *testing.T) {
	patch := CandidateScreeningState{
		ApplicantName: "a", TargetRole: "b", YearsOfExp: 1, ResumePath: "c",
		ResumeFacts: map[string]any{"k": 1}, TechReview: map[string]any{"k": 2}, HRReview: map[string]any{"k": 3},
		ConflictReasons: []string{"x"}, DebateLog: []Message{{Speaker: "s", Content: "c"}},
		IsConsensus: true, ReconciliationAttempts: 1, ReviewFeedback: "f",
		FinalDecision: "합격", InterviewQuestions: []string{"q"}, NotionURL: "u",
	}
	got := Merge(CandidateScreeningState{}, patch)
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(patch)
	if string(a) != string(b) {
		t.Fatalf("Merge 가 빠뜨린 필드가 있다:\n got %s\nwant %s", a, b)
	}
}

func TestMergeInGraph(t *testing.T) {
	g := engine.NewGraph[CandidateScreeningState]()
	g.AddNode("tech", func(ctx context.Context, s CandidateScreeningState) (CandidateScreeningState, error) {
		return CandidateScreeningState{
			TechReview:      map[string]any{"score": 5},
			ConflictReasons: []string{"기술은 우수"},
			DebateLog:       []Message{{Speaker: "tech", Content: "합격 의견"}},
		}, nil
	})
	g.AddNode("hr", func(ctx context.Context, s CandidateScreeningState) (CandidateScreeningState, error) {
		return CandidateScreeningState{
			HRReview:        map[string]any{"score": 2},
			ConflictReasons: []string{"희망 연봉 초과"},
			DebateLog:       []Message{{Speaker: "hr", Content: "보류 의견"}},
		}, nil
	})
	g.AddEdge("tech", "hr")
	g.AddEdge("hr", engine.End)
	g.SetEntry("tech")
	g.SetMerge(Merge)

	saver := engine.NewMemorySaver()
	c, err := g.Compile(saver)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Invoke(context.Background(), "t1", CandidateScreeningState{ApplicantName: "김철수"})
	if err != nil {
		t.Fatal(err)
	}
	if got.ApplicantName != "김철수" || got.TechReview["score"] != 5 || got.HRReview["score"] != 2 ||
		!slices.Equal(got.ConflictReasons, []string{"기술은 우수", "희망 연봉 초과"}) || len(got.DebateLog) != 2 {
		t.Fatalf("그래프 결과: %+v", got)
	}

	last, _ := saver.LoadLatest(context.Background(), "t1")
	if !strings.Contains(string(last.State), `"conflict_reasons":["기술은 우수","희망 연봉 초과"]`) {
		t.Fatalf("체크포인트의 JSON 키/값: %s", last.State)
	}
}
