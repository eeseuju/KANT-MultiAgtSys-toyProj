package screening

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"hrscreener/internal/engine"
	"hrscreener/internal/llm"
	"hrscreener/internal/mcpclient"
	"hrscreener/internal/publish"
	"hrscreener/internal/salarymcp"
	"hrscreener/internal/source"
)

const (
	factsReply     = `{"name":"김하늘","years_of_exp":5,"desired_salary_man_won":6500,"education":"학사","job_changes":2,"skills":["Go"]}`
	consensusReply = "```json\n" + `{"is_consensus":true,"final_decision":"조건부합격","conflict_reasons":["기술은 우수하나 희망 연봉 초과"],"interview_questions":["q1","q2","q3"]}` + "\n```"
)

var (
	techReplies = []string{
		`{"score":4,"comment":"Go 서비스 운영 경험이 탄탄함","concerns":[]}`,
		`{"score":4,"comment":"연봉은 협의 가능하다고 봄","concerns":[]}`,
	}
	hrReplies = []string{
		`{"score":2,"comment":"희망 연봉이 높고 이직이 잦음","concerns":["연봉","이직"]}`,
		`{"score":3,"comment":"기술이 좋다면 조건부로 가능","concerns":["연봉"]}`,
	}
)

// rolePrompts 는 역할 이름과 그 역할 프롬프트의 첫머리다.
var rolePrompts = map[string]string{
	"서류 검증 담당자": "당신은 채용 서류 검증 담당자",
	"실무 기술 리드":  "당신은 실무 기술 리드",
	"HR 담당관":    "당신은 HR 담당관",
	"심사 합의 담당자": "당신은 심사 합의 담당자",
}

// router 는 시스템 프롬프트의 첫머리(역할)에 따라 준비한 답을 순서대로 돌려주는 가짜 LLM 이다.
// 서브팀과 토론팀이 동시에 부르므로, 호출 순서에 기대는 llm.Mock 은 쓸 수 없다.
type router struct {
	mu      sync.Mutex
	queues  map[string][]string // 역할 → 남은 답
	calls   map[string]int      // 역할 → 호출 수
	inputs  map[string][]string // 역할 → 받은 질문들
	onCall  func(role string)   // 호출 직전에 부르는 훅 (동시성 시험용)
	unknown []string
}

func newRouter(queues map[string][]string) *router {
	return &router{queues: queues, calls: map[string]int{}, inputs: map[string][]string{}}
}

func (r *router) Chat(ctx context.Context, msgs []llm.Message) (llm.Response, error) {
	system, user := msgs[0].Content, msgs[1].Content
	role := ""
	for label, start := range rolePrompts {
		if strings.HasPrefix(system, start) {
			role = label
		}
	}
	if r.onCall != nil {
		r.onCall(role)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls[role]++
	r.inputs[role] = append(r.inputs[role], user)
	q := r.queues[role]
	if role == "" || len(q) == 0 {
		return llm.Response{}, fmt.Errorf("router: %q 역할의 준비된 답이 없다", role)
	}
	r.queues[role] = q[1:]
	return llm.Response{Text: q[0], Model: "router"}, nil
}

func (r *router) count(role string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls[role]
}

func fullQueues() map[string][]string {
	return map[string][]string{
		"서류 검증 담당자": {factsReply},
		"실무 기술 리드":  slices.Clone(techReplies),
		"HR 담당관":    slices.Clone(hrReplies),
		"심사 합의 담당자": {consensusReply},
	}
}

func newDeps(t *testing.T, queues map[string][]string) (Deps, *router, string) {
	t.Helper()
	r := newRouter(queues)
	out := t.TempDir()
	return Deps{
		Llm:       r,
		Source:    source.Local{Root: "../../testdata/resumes"},
		Publisher: publish.File{Dir: out},
	}, r, out
}

func input() CandidateScreeningState {
	return CandidateScreeningState{ThreadID: "id1", ResumePath: "sample.txt", TargetRole: "백엔드 개발자"}
}

func timeoutCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestFullGraphWithRouter(t *testing.T) {
	d, r, out := newDeps(t, fullQueues())
	saver := engine.NewMemorySaver()
	c, err := NewGraph(d).Compile(saver)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Invoke(timeoutCtx(t), "t1", input())
	if err != nil {
		t.Fatal(err)
	}

	if got.ApplicantName != "김하늘" || got.YearsOfExp != 5 || got.FinalDecision != "조건부합격" || !got.IsConsensus {
		t.Fatalf("최종 상태: %+v", got)
	}
	// 토론: 2라운드 = 발언 4개, tech → hr → tech → hr 순서
	if len(got.DebateLog) != 4 {
		t.Fatalf("토론 기록: %+v", got.DebateLog)
	}
	for i, speaker := range []string{"tech", "hr", "tech", "hr"} {
		if got.DebateLog[i].Speaker != speaker {
			t.Fatalf("%d 번째 발언자는 %s 여야 함: %+v", i, speaker, got.DebateLog)
		}
	}
	// 각자의 마지막 발언이 최종 평가다.
	if got.TechReview["score"] != 4.0 || got.HRReview["score"] != 3.0 {
		t.Fatalf("평가: %+v %+v", got.TechReview, got.HRReview)
	}
	if got.ResumeFacts["name"] != "김하늘" || got.ResumeFacts["salary_check"] == nil {
		t.Fatalf("서브팀 결과: %+v", got.ResumeFacts)
	}
	if !slices.Equal(got.InterviewQuestions, []string{"q1", "q2", "q3"}) || got.ResumePath != "sample.txt" {
		t.Fatalf("질문/입력: %+v", got)
	}
	want := filepath.Join(out, "김하늘_id1.md")
	if got.NotionURL != want {
		t.Fatalf("NotionURL = %q, 기대 %q", got.NotionURL, want)
	}
	if md, err := os.ReadFile(want); err != nil || !strings.Contains(string(md), "조건부합격") {
		t.Fatalf("발행 문서: %v\n%s", err, md)
	}

	// LLM 호출: 서류 1 + 토론 4 + 합의 1
	if r.count("서류 검증 담당자") != 1 || r.count("실무 기술 리드") != 2 || r.count("HR 담당관") != 2 || r.count("심사 합의 담당자") != 1 {
		t.Fatalf("호출 수: %+v", r.calls)
	}
	// 두 번째 발언자는 앞선 발언을 보고 말한다.
	if !strings.Contains(r.inputs["HR 담당관"][0], "Go 서비스 운영 경험이 탄탄함") ||
		!strings.Contains(r.inputs["실무 기술 리드"][1], "희망 연봉이 높고 이직이 잦음") {
		t.Fatalf("토론이 서로의 발언을 받지 못했다:\n%v\n%v", r.inputs["HR 담당관"], r.inputs["실무 기술 리드"])
	}
	// 합의 노드는 서브팀의 사실(연봉 검증 포함)을 본다.
	if !strings.Contains(r.inputs["심사 합의 담당자"][0], "salary_check") {
		t.Fatalf("합의 노드가 사실을 받지 못했다: %s", r.inputs["심사 합의 담당자"][0])
	}

	// 체크포인트: supervisor, teams/갈래 2개, teams, consensus, publish
	cps, _ := saver.List(context.Background(), "t1")
	if len(cps) != 6 || cps[5].Status != engine.StatusDone {
		t.Fatalf("체크포인트 %d개: %+v", len(cps), cps)
	}
}

func TestTeamsRunConcurrently(t *testing.T) {
	d, r, _ := newDeps(t, fullQueues())
	techStarted := make(chan struct{})
	var once sync.Once
	r.onCall = func(role string) {
		switch role {
		case "실무 기술 리드":
			once.Do(func() { close(techStarted) })
		case "서류 검증 담당자":
			// 토론이 시작되기를 기다린다. 두 팀이 순서대로 돌면 영원히 오지 않는다.
			select {
			case <-techStarted:
			case <-time.After(5 * time.Second):
			}
		}
	}
	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	start := time.Now()
	if _, err := c.Invoke(timeoutCtx(t), "t1", input()); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 4*time.Second {
		t.Fatalf("서브팀이 토론을 기다리느라 5초 가까이 걸렸다: 동시에 돌지 않는다 (%v)", time.Since(start))
	}
}

func TestGraphFailures(t *testing.T) {
	without := func(role string, keep int) map[string][]string {
		q := fullQueues()
		q[role] = q[role][:keep]
		return q
	}
	cases := []struct {
		name   string
		queues map[string][]string
		input  CandidateScreeningState
		inErr  string // 에러 메시지에 들어 있어야 할 노드 이름
		failAt string // 실패 체크포인트가 가리킬 노드
	}{
		{"서류 JSON 아님", map[string][]string{"서류 검증 담당자": {"죄송합니다"}, "실무 기술 리드": techReplies, "HR 담당관": hrReplies}, input(), "extract_facts", NodeTeams},
		{"토론 JSON 아님", map[string][]string{"서류 검증 담당자": {factsReply}, "실무 기술 리드": {"죄송합니다"}, "HR 담당관": hrReplies}, input(), NodeDebate, NodeTeams},
		{"토론 중 LLM 답이 모자람", without("HR 담당관", 1), input(), NodeDebate, NodeTeams},
		{"허용되지 않는 판정", func() map[string][]string {
			q := fullQueues()
			q["심사 합의 담당자"] = []string{`{"is_consensus":true,"final_decision":"보류","interview_questions":["a","b","c"]}`}
			return q
		}(), input(), NodeConsensus, NodeConsensus},
		{"질문이 3개 아님", func() map[string][]string {
			q := fullQueues()
			q["심사 합의 담당자"] = []string{`{"is_consensus":true,"final_decision":"합격","interview_questions":["a"]}`}
			return q
		}(), input(), NodeConsensus, NodeConsensus},
		{"경로 없음", fullQueues(), CandidateScreeningState{TargetRole: "x"}, NodeSupervisor, NodeSupervisor},
		{"접수 ID 없음", fullQueues(), CandidateScreeningState{ResumePath: "sample.txt", TargetRole: "x"}, NodeSupervisor, NodeSupervisor},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, _, _ := newDeps(t, tc.queues)
			saver := engine.NewMemorySaver()
			c, _ := NewGraph(d).Compile(saver)
			_, err := c.Invoke(timeoutCtx(t), "t", tc.input)
			if err == nil || !strings.Contains(err.Error(), tc.inErr) {
				t.Fatalf("에러에 %q 가 들어 있어야 함: %v", tc.inErr, err)
			}
			cps, _ := saver.List(context.Background(), "t")
			last := cps[len(cps)-1]
			if last.Status != engine.StatusFailed || last.NextNode != tc.failAt {
				t.Fatalf("실패 체크포인트: %+v", last)
			}
		})
	}
}

// 토론이 실패해도 끝난 서브팀의 결과는 저장돼 있고, 이어서 실행하면 서브팀은 다시 돌지 않는다.
func TestResumeSkipsFinishedVerifyTeam(t *testing.T) {
	q := fullQueues()
	q["HR 담당관"] = q["HR 담당관"][:1] // 두 번째 HR 발언이 없어 토론이 실패한다
	d, r, _ := newDeps(t, q)
	saver := engine.NewMemorySaver()
	c, _ := NewGraph(d).Compile(saver)
	ctx := timeoutCtx(t)
	if _, err := c.Invoke(ctx, "t1", input()); err == nil {
		t.Fatal("토론이 실패해야 한다")
	}
	if r.count("서류 검증 담당자") != 1 {
		t.Fatalf("서류 호출 수: %d", r.count("서류 검증 담당자"))
	}

	// 서류 검증 답은 더 준비하지 않는다. 서브팀이 다시 돌면 에러가 난다.
	d2, r2, _ := newDeps(t, map[string][]string{
		"실무 기술 리드":  slices.Clone(techReplies),
		"HR 담당관":    slices.Clone(hrReplies),
		"심사 합의 담당자": {consensusReply},
	})
	d2.Publisher = d.Publisher
	c2, _ := NewGraph(d2).Compile(saver)
	got, err := c2.Resume(ctx, "t1")
	if err != nil {
		t.Fatalf("이어서 실행 실패: %v", err)
	}
	if got.FinalDecision != "조건부합격" || got.ResumeFacts["name"] != "김하늘" || len(got.DebateLog) != 4 {
		t.Fatalf("이어서 실행한 결과: %+v", got)
	}
	if r2.count("서류 검증 담당자") != 0 {
		t.Fatalf("끝난 서브팀이 다시 실행됐다")
	}
}

func TestMockExhaustedIsReported(t *testing.T) {
	m := llm.NewMock(factsReply)
	d, _, _ := newDeps(t, nil)
	d.Llm = m
	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	_, err := c.Invoke(timeoutCtx(t), "t", input())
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

// fakeSalary 는 받은 인자를 기록하고 정해진 답을 돌려주는 가짜 연봉 조회기다.
type fakeSalary struct {
	mu             sync.Mutex
	years, desired int
	calls          int
}

func (f *fakeSalary) Check(ctx context.Context, years, desired int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.years, f.desired = years, desired
	return "밴드 초과", nil
}

func TestVerifyTeamSalaryCheck(t *testing.T) {
	d, _, out := newDeps(t, fullQueues())
	fs := &fakeSalary{}
	d.Salary = fs
	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	got, err := c.Invoke(timeoutCtx(t), "t1", input())
	if err != nil {
		t.Fatal(err)
	}
	if fs.calls != 1 || fs.years != 5 || fs.desired != 6500 {
		t.Fatalf("연봉 조회기 호출: %+v", fs)
	}
	if got.ResumeFacts["salary_check"] != "밴드 초과" || got.ResumeFacts["name"] != "김하늘" {
		t.Fatalf("서브팀 결과가 바깥 상태로 오지 않았다: %+v", got.ResumeFacts)
	}
	md, _ := os.ReadFile(filepath.Join(out, "김하늘_id1.md"))
	if !strings.Contains(string(md), "| 연봉 사전 검증 | 밴드 초과 |") {
		t.Fatalf("문서에 연봉 검증이 없다:\n%s", md)
	}
}

func TestVerifyTeamDefaultSalaryStub(t *testing.T) {
	d, _, _ := newDeps(t, fullQueues()) // Salary 를 안 넣어도 동작해야 한다
	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	got, err := c.Invoke(timeoutCtx(t), "t1", input())
	if err != nil || !strings.HasPrefix(got.ResumeFacts["salary_check"].(string), "미확인") {
		t.Fatalf("기본 가짜: %v %+v", err, got.ResumeFacts)
	}
}

func TestVerifyTeamNoSalaryInfo(t *testing.T) {
	// 연차나 희망 연봉이 없으면 연봉 조회기를 부르지 않는다.
	q := fullQueues()
	q["서류 검증 담당자"] = []string{`{"name":"김하늘"}`}
	d, _, _ := newDeps(t, q)
	fs := &fakeSalary{}
	d.Salary = fs
	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	got, err := c.Invoke(timeoutCtx(t), "t1", input())
	if err != nil || fs.calls != 0 || !strings.HasPrefix(got.ResumeFacts["salary_check"].(string), "미확인") {
		t.Fatalf("정보 없음: %v calls=%d %+v", err, fs.calls, got.ResumeFacts)
	}
}

func TestVerifyTeamReadsPDF(t *testing.T) {
	d, r, _ := newDeps(t, fullQueues())
	in := input()
	in.ResumePath = "sample.pdf"
	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	if _, err := c.Invoke(timeoutCtx(t), "t1", in); err != nil {
		t.Fatal(err)
	}
	// 서류 검증 질문에도, 토론 질문에도 PDF 에서 뽑은 글자가 들어갔다.
	if !strings.Contains(r.inputs["서류 검증 담당자"][0], "Go 서비스 운영") || !strings.Contains(r.inputs["실무 기술 리드"][0], "Go 서비스 운영") {
		t.Fatalf("PDF 글자가 LLM 에 전달되지 않았다")
	}
}

func TestVerifyTeamBadPDFFails(t *testing.T) {
	d, _, _ := newDeps(t, fullQueues())
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "fake.pdf"), []byte("PDF 아님"), 0o644)
	d.Source = source.Local{Root: dir}
	in := input()
	in.ResumePath = "fake.pdf"
	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	_, err := c.Invoke(timeoutCtx(t), "t1", in)
	if err == nil || !strings.Contains(err.Error(), NodeVerify) {
		t.Fatalf("서브팀(또는 토론)에서 실패해야 함: %v", err)
	}
}

// 진짜 LLM 으로 전체 그래프를 한 번 돌린다. LLM 호출 6번을 쓰므로 LLM_LIVE=1 일 때만 돈다.
func TestFullGraphLive(t *testing.T) {
	if os.Getenv("LLM_LIVE") != "1" {
		t.Skip("LLM_LIVE=1 일 때만 실제 서버를 호출한다")
	}
	l, err := llm.NewHTTPFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	d, _, _ := newDeps(t, nil)
	d.Llm = l
	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	// 진짜 서버는 호출마다 수 초 걸리고 순서대로 6번이라 10초 제한(timeoutCtx)으로는 모자란다.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	got, err := c.Invoke(ctx, "live", input())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("판정: %s, 합의: %t, 토론 %d 발언, 질문 %d개, 문서: %s", got.FinalDecision, got.IsConsensus, len(got.DebateLog), len(got.InterviewQuestions), got.NotionURL)
}

// 진짜 연봉 MCP 서버(테스트용 HTTP 서버)와 어댑터를 붙여 전체 그래프를 돌려 본다.
func TestFullGraphWithSalaryMCP(t *testing.T) {
	ts := httptest.NewServer(salarymcp.NewHandler(salarymcp.NewServer()))
	defer ts.Close()
	d, _, _ := newDeps(t, fullQueues()) // 서류 답: 5년차, 희망 6500만원
	d.Salary = mcpclient.NewSalary(ts.URL)
	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	got, err := c.Invoke(timeoutCtx(t), "t1", input())
	if err != nil {
		t.Fatal(err)
	}
	v, _ := got.ResumeFacts["salary_check"].(string)
	if !strings.Contains(v, "밴드 초과") || !strings.Contains(v, "상한보다 500만원") {
		t.Fatalf("salary_check = %q", v)
	}
}

// 연봉 서버가 죽어 있어도 심사는 끝까지 간다. 대신 결과에 "검사기 비활성화"로 남긴다.
func TestFullGraphSalaryServerDown(t *testing.T) {
	ts := httptest.NewServer(http.NotFoundHandler())
	endpoint := ts.URL
	ts.Close()
	d, _, _ := newDeps(t, fullQueues())
	d.Salary = mcpclient.NewSalary(endpoint)
	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	got, err := c.Invoke(timeoutCtx(t), "t1", input())
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := got.ResumeFacts["salary_check"].(string); !strings.Contains(v, "검사기 비활성화") || !strings.Contains(v, "연봉 MCP 연결 실패") {
		t.Fatalf("salary_check = %q", v)
	}
}

// 담당자가 연봉 검사를 끄면 연봉 서버를 아예 부르지 않는다.
func TestFullGraphSkipSalary(t *testing.T) {
	d, _, _ := newDeps(t, fullQueues())
	d.Salary = failSalary{}
	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	in := input()
	in.SkipSalary = true
	got, err := c.Invoke(timeoutCtx(t), "t1", in)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := got.ResumeFacts["salary_check"].(string); !strings.Contains(v, "검사기 비활성화") {
		t.Fatalf("salary_check = %q", v)
	}
}

type failSalary struct{}

func (failSalary) Check(context.Context, int, int) (string, error) {
	panic("연봉 검사를 껐는데 호출됨")
}

func TestFactNumReadsStringsToo(t *testing.T) {
	for in, want := range map[any]float64{float64(5): 5, "5": 5, "6,500만원": 6500, "5.5년": 5.5, "협의": 0, nil: 0} {
		if got := factNum(in); got != want {
			t.Errorf("factNum(%v) = %v, 기대 %v", in, got, want)
		}
	}
}

// 신입·전환 지원자(연차 0)도 희망 연봉이 있으면 검사한다.
func TestVerifyTeamChecksSalaryForZeroYears(t *testing.T) {
	q := fullQueues()
	q["서류 검증 담당자"] = []string{`{"name":"정다온","years_of_exp":0,"desired_salary_man_won":"연 4,200만원"}`}
	d, _, _ := newDeps(t, q)
	fs := &fakeSalary{}
	d.Salary = fs
	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	if _, err := c.Invoke(timeoutCtx(t), "t1", input()); err != nil || fs.calls != 1 {
		t.Fatalf("err=%v calls=%d", err, fs.calls)
	}
}
