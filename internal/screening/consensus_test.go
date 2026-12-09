package screening

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"hrscreener/internal/engine"
)

const noConsensusReply = `{"is_consensus":false,"final_decision":"조건부합격","conflict_reasons":["희망 연봉 수준 이견","이직 이력 해석 이견"],"interview_questions":["q1","q2","q3"]}`

// loopQueues 는 토론을 두 번 돌 만큼의 답(실무 4, HR 4)과 합의 답들을 준비한다.
func loopQueues(consensus ...string) map[string][]string {
	q := fullQueues()
	q["실무 기술 리드"] = slices.Concat(techReplies, techReplies)
	q["HR 담당관"] = slices.Concat(hrReplies, hrReplies)
	q["심사 합의 담당자"] = consensus
	return q
}

// path 는 체크포인트에 남은 노드 이름을 순서대로 모은다. (병렬 갈래 기록 "teams/..." 는 끝나는 순서가 달라서 뺀다.)
func path(t *testing.T, saver engine.Checkpointer, thread string) []string {
	t.Helper()
	cps, err := saver.(*engine.MemorySaver).List(context.Background(), thread)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, cp := range cps {
		if !strings.Contains(cp.Node, "/") {
			names = append(names, cp.Node)
		}
	}
	return names
}

func TestReconsiderOnce(t *testing.T) {
	d, r, _ := newDeps(t, loopQueues(noConsensusReply, consensusReply))
	saver := engine.NewMemorySaver()
	c, _ := NewGraph(d).Compile(saver)
	got, err := c.Invoke(timeoutCtx(t), "t1", input())
	if err != nil {
		t.Fatal(err)
	}
	if !got.IsConsensus || got.ReconciliationAttempts != 1 {
		t.Fatalf("합의 %t, 실패 횟수 %d", got.IsConsensus, got.ReconciliationAttempts)
	}
	// 서류 검증은 한 번만, 토론은 두 번(4+4), 합의는 두 번.
	if r.count("서류 검증 담당자") != 1 || r.count("실무 기술 리드") != 4 || r.count("HR 담당관") != 4 || r.count("심사 합의 담당자") != 2 {
		t.Fatalf("호출 수: %+v", r.calls)
	}
	if len(got.DebateLog) != 8 {
		t.Fatalf("토론 기록이 쌓여야 한다: %d", len(got.DebateLog))
	}
	// 재심의 토론(실무 리드의 3번째 호출)만 지난 쟁점을 받는다.
	if strings.Contains(r.inputs["실무 기술 리드"][0], "남은 쟁점") || !strings.Contains(r.inputs["실무 기술 리드"][2], "희망 연봉 수준 이견; 이직 이력 해석 이견") {
		t.Fatalf("쟁점 전달: 처음=%q 재심의=%q", r.inputs["실무 기술 리드"][0], r.inputs["실무 기술 리드"][2])
	}
	// 첫 합의는 마지막 판단이 아니고 두 번째는 마지막이다.
	if strings.Contains(r.inputs["심사 합의 담당자"][0], "마지막 판단") || !strings.Contains(r.inputs["심사 합의 담당자"][1], "마지막 판단") {
		t.Fatalf("합의 입력: %v", r.inputs["심사 합의 담당자"])
	}
	want := []string{"main_supervisor", "teams", "consensus", "main_supervisor", "debate_retry", "consensus", "publish_notion"}
	if p := path(t, saver, "t1"); !slices.Equal(p, want) {
		t.Fatalf("지나간 길: %v", p)
	}
}

func TestStopsAtReconciliationLimit(t *testing.T) {
	// 세 번째 답(consensusReply)은 쓰이면 안 된다.
	d, r, _ := newDeps(t, loopQueues(noConsensusReply, noConsensusReply, consensusReply))
	saver := engine.NewMemorySaver()
	c, _ := NewGraph(d).Compile(saver)
	got, err := c.Invoke(timeoutCtx(t), "t1", input())
	if err != nil {
		t.Fatal(err)
	}
	if got.IsConsensus || got.ReconciliationAttempts != maxReconciliations || got.NotionURL == "" {
		t.Fatalf("한도에서 합의 없이 내보내야 한다: %+v", got)
	}
	if r.count("심사 합의 담당자") != 2 {
		t.Fatalf("합의 호출 수: %d", r.count("심사 합의 담당자"))
	}
	// 충돌 사유는 판단마다 이어 붙는다 (2 + 2).
	if len(got.ConflictReasons) != 4 {
		t.Fatalf("충돌 사유: %v", got.ConflictReasons)
	}
	if p := path(t, saver, "t1"); p[len(p)-1] != "publish_notion" || len(p) != 7 {
		t.Fatalf("지나간 길: %v", p)
	}
}

func TestRouters(t *testing.T) {
	tests := []struct {
		name string
		got  string
		want string
	}{
		{"처음 들어오면 두 팀", afterSupervisor(CandidateScreeningState{}), NodeTeams},
		{"재심의로 돌아오면 토론팀만", afterSupervisor(CandidateScreeningState{ReconciliationAttempts: 1}), NodeRetry},
		{"합의하면 발행", afterConsensus(CandidateScreeningState{IsConsensus: true}), NodePublish},
		{"합의 못 했고 한도 전이면 되돌아감", afterConsensus(CandidateScreeningState{ReconciliationAttempts: 1}), NodeSupervisor},
		{"한도에 이르면 합의 못 해도 발행", afterConsensus(CandidateScreeningState{ReconciliationAttempts: 2}), NodePublish},
		{"합의했으면 실패 횟수가 있어도 발행", afterConsensus(CandidateScreeningState{IsConsensus: true, ReconciliationAttempts: 1}), NodePublish},
	}
	for _, tc := range tests {
		if tc.got != tc.want {
			t.Errorf("%s: %q, 기대 %q", tc.name, tc.got, tc.want)
		}
	}
}

// 재심의 토론이 도중에 실패해도, 이어서 실행하면 그 자리(debate_retry)부터 다시 한다.
func TestResumeInsideLoop(t *testing.T) {
	q := loopQueues(noConsensusReply, consensusReply)
	q["HR 담당관"] = slices.Clone(hrReplies) // 재심의 토론에서 HR 담당관의 답이 모자란다
	d, r, _ := newDeps(t, q)
	saver := engine.NewMemorySaver()
	c, _ := NewGraph(d).Compile(saver)
	if _, err := c.Invoke(timeoutCtx(t), "t1", input()); err == nil || !strings.Contains(err.Error(), NodeRetry) {
		t.Fatalf("재심의 토론에서 실패해야 함: %v", err)
	}
	last, _ := saver.LoadLatest(context.Background(), "t1")
	if last.Status != engine.StatusFailed || last.NextNode != NodeRetry {
		t.Fatalf("마지막 기록: %+v", last)
	}

	// 답을 채우고 이어서 실행한다. 처음부터가 아니라 debate_retry 부터다.
	r.queues["실무 기술 리드"] = slices.Clone(techReplies)
	r.queues["HR 담당관"] = slices.Clone(hrReplies)
	got, err := c.Resume(timeoutCtx(t), "t1")
	if err != nil {
		t.Fatal(err)
	}
	if !got.IsConsensus || got.ReconciliationAttempts != 1 || len(got.DebateLog) != 8 {
		t.Fatalf("이어서 실행한 결과: %+v", got)
	}
	if r.count("서류 검증 담당자") != 1 {
		t.Fatalf("서류 검증을 다시 하면 안 된다: %d", r.count("서류 검증 담당자"))
	}
}

// 이름이 같은 두 지원자가 접수 ID 가 다르면 결과 문서가 서로 덮어쓰이지 않는다.
func TestSameNameDifferentThreadsKeepSeparateDossiers(t *testing.T) {
	d, r, out := newDeps(t, fullQueues())
	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	var paths []string
	for _, id := range []string{"id1", "id2"} {
		in := input()
		in.ThreadID = id
		got, err := c.Invoke(timeoutCtx(t), id, in)
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, got.NotionURL)
		r.queues = fullQueues() // 두 번째 심사를 위해 답을 다시 채운다
	}
	if paths[0] == paths[1] {
		t.Fatalf("같은 파일에 썼다: %v", paths)
	}
	for i, id := range []string{"id1", "id2"} {
		md, err := os.ReadFile(paths[i])
		if err != nil || !strings.Contains(string(md), "| 심사 ID | "+id+" |") {
			t.Fatalf("%s 문서: %v\n%s", id, err, md)
		}
	}
	if entries, _ := os.ReadDir(out); len(entries) != 2 {
		t.Fatalf("문서가 2개여야 한다: %d", len(entries))
	}
}
