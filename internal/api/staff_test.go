package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"hrscreener/internal/domain"
	"hrscreener/internal/engine"
	"hrscreener/internal/llm"
	"hrscreener/internal/screening"
)

const staffToken = "staff-token-0123456789"

func withStaff(c *Config) { c.StaffToken = staffToken }

func staffGet(h http.Handler, path, token, addr string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if addr != "" {
		req.RemoteAddr = addr
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestStaffDisabledWithoutToken(t *testing.T) {
	e := newEnv(t, fakeLlm{})
	if rec := staffGet(e.h, "/v1/staff/submissions", staffToken, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("토큰을 안 정했으면 경로가 없어야 한다: %d", rec.Code)
	}
}

func TestStaffAuth(t *testing.T) {
	e := newEnv(t, fakeLlm{}, withStaff)
	rc := submitOK(t, e)
	waitDone(t, e)
	for name, tok := range map[string]string{"없음": "", "틀림": "wrong-token", "조회 코드는 담당자 토큰이 아님": rc.AccessCode} {
		rec := staffGet(e.h, "/v1/staff/submissions", tok, "")
		if rec.Code != http.StatusUnauthorized || rec.Header().Get("WWW-Authenticate") != "Bearer" {
			t.Errorf("%s: %d %v", name, rec.Code, rec.Header())
		}
	}
	// Bearer 접두어가 없는 토큰은 거절
	req := httptest.NewRequest("GET", "/v1/staff/submissions", nil)
	req.Header.Set("Authorization", staffToken)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("접두어 없음: %d", rec.Code)
	}
	if rec := staffGet(e.h, "/v1/staff/submissions", staffToken, ""); rec.Code != http.StatusOK {
		t.Errorf("맞는 토큰: %d %s", rec.Code, rec.Body)
	}
	// 담당자 토큰으로 지원자 조회를 열 수는 없다
	req = httptest.NewRequest("GET", "/v1/candidate/"+rc.ThreadID+"/dossier", nil)
	req.Header.Set("X-Access-Code", staffToken)
	rec = httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("담당자 토큰으로 지원자 조회: %d", rec.Code)
	}
}

func TestStaffAuthBruteForceIsSlowed(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	e := newEnv(t, fakeLlm{}, withStaff, func(c *Config) { c.Now = clk.Now })
	for i := range 10 {
		if rec := staffGet(e.h, "/v1/staff/submissions", "guess", "10.0.0.9:1"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%d 번째 틀림: %d", i, rec.Code)
		}
	}
	rec := staffGet(e.h, "/v1/staff/submissions", "guess", "10.0.0.9:2")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("11번째: %d %v", rec.Code, rec.Header())
	}
	// 막힌 동안에는 맞는 토큰도 받지 않는다 (아니면 맞았는지 틀렸는지가 새어 나간다)
	if rec := staffGet(e.h, "/v1/staff/submissions", staffToken, "10.0.0.9:3"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("막힌 IP 의 맞는 토큰: %d", rec.Code)
	}
	// 다른 IP 는 영향이 없다
	if rec := staffGet(e.h, "/v1/staff/submissions", staffToken, "10.0.0.8:1"); rec.Code != http.StatusOK {
		t.Fatalf("다른 IP: %d", rec.Code)
	}
	clk.Advance(61 * time.Second)
	if rec := staffGet(e.h, "/v1/staff/submissions", staffToken, "10.0.0.9:4"); rec.Code != http.StatusOK {
		t.Fatalf("창이 지난 뒤: %d", rec.Code)
	}
	// 맞는 요청은 실패 횟수를 올리지 않는다
	for range 30 {
		if rec := staffGet(e.h, "/v1/staff/submissions", staffToken, "10.0.0.7:1"); rec.Code != http.StatusOK {
			t.Fatalf("맞는 토큰을 반복: %d", rec.Code)
		}
	}
}

func TestStaffListAndDetail(t *testing.T) {
	e := newEnv(t, fakeLlm{}, withStaff)
	a := submitOK(t, e)
	waitDone(t, e)
	time.Sleep(2 * time.Millisecond) // 접수 시각이 달라지게
	b := submitOK(t, e)
	waitDone(t, e)

	rec := staffGet(e.h, "/v1/staff/submissions", staffToken, "")
	var list struct {
		Submissions []staffItem `json:"submissions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Submissions) != 2 {
		t.Fatalf("목록: %v %s", err, rec.Body)
	}
	if list.Submissions[0].ThreadID != b.ThreadID || list.Submissions[1].ThreadID != a.ThreadID {
		t.Errorf("최근 것이 먼저여야 한다: %v", list.Submissions)
	}
	it := list.Submissions[0]
	if it.Status != "done" || it.Stage != "done" || it.ApplicantName != "김하늘" || it.FinalDecision != "합격" || it.IsConsensus == nil || !*it.IsConsensus || it.Role != "백엔드 개발자" {
		t.Errorf("목록 항목: %+v", it)
	}

	if rec := staffGet(e.h, "/v1/staff/submissions?limit=1", staffToken, ""); !strings.Contains(rec.Body.String(), b.ThreadID) || strings.Contains(rec.Body.String(), a.ThreadID) {
		t.Errorf("limit=1: %s", rec.Body)
	}
	for _, q := range []string{"0", "201", "abc", "-1"} {
		if rec := staffGet(e.h, "/v1/staff/submissions?limit="+q, staffToken, ""); rec.Code != http.StatusBadRequest {
			t.Errorf("limit=%s: %d", q, rec.Code)
		}
	}

	rec = staffGet(e.h, "/v1/staff/submissions/"+a.ThreadID, staffToken, "")
	var d staffDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil || rec.Code != 200 {
		t.Fatalf("상세: %d %v %s", rec.Code, err, rec.Body)
	}
	if d.YearsOfExp != 5 || len(d.DebateLog) == 0 || len(d.InterviewQuestions) != 3 || d.ApplicantName != "김하늘" {
		t.Errorf("상세 내용: %+v", d)
	}
	// 내부 값은 나가지 않는다
	for _, bad := range []string{"code_hash", a.AccessCode, e.upload, ".txt", "resume"} {
		if strings.Contains(rec.Body.String(), bad) {
			t.Errorf("상세에 %q 가 있다: %s", bad, rec.Body)
		}
	}
	if rec := staffGet(e.h, "/v1/staff/submissions/없는id", staffToken, ""); rec.Code != http.StatusNotFound {
		t.Errorf("없는 접수: %d", rec.Code)
	}
}

func TestStaffDetailOfFailedAndRunning(t *testing.T) {
	e := newEnv(t, llm.NewMock(), withStaff)
	rc := submitOK(t, e)
	waitDone(t, e)
	var d staffDetail
	rec := staffGet(e.h, "/v1/staff/submissions/"+rc.ThreadID, staffToken, "")
	json.Unmarshal(rec.Body.Bytes(), &d)
	if d.Status != "failed" || d.Stage != "failed" || d.FailedAt == "" {
		t.Fatalf("실패한 접수: %+v", d)
	}
	if d.DebateLog == nil || d.InterviewQuestions == nil || d.ConflictReasons == nil {
		t.Errorf("빈 목록은 null 이 아니라 []: %s", rec.Body)
	}

	gate := make(chan struct{})
	e2 := newEnv(t, blockedLlm{gate}, withStaff)
	rc2 := submitOK(t, e2)
	deadline := time.Now().Add(3 * time.Second)
	var stage string
	for time.Now().Before(deadline) {
		rec := staffGet(e2.h, "/v1/staff/submissions/"+rc2.ThreadID, staffToken, "")
		var d2 staffDetail
		json.Unmarshal(rec.Body.Bytes(), &d2)
		if stage = d2.Stage; stage == "review" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if stage != "review" {
		t.Errorf("LLM 이 막힌 동안 단계가 review 여야 한다: %q", stage)
	}
	close(gate)
	waitDone(t, e2)
}

func TestCandidateSeesStageButNotDetails(t *testing.T) {
	e := newEnv(t, fakeLlm{})
	rc := submitOK(t, e)
	waitDone(t, e)
	body := get(e.h, rc.ThreadID, rc.AccessCode).Body.String()
	if !strings.Contains(body, `"stage":"done"`) {
		t.Errorf("단계가 없다: %s", body)
	}
	for _, bad := range []string{"김하늘", "debate", "interview", "failed_at"} {
		if strings.Contains(body, bad) {
			t.Errorf("지원자 응답에 %q: %s", bad, body)
		}
	}
}

func TestProgressTable(t *testing.T) {
	cp := func(st engine.Status, node, next string) *engine.Checkpoint {
		return &engine.Checkpoint{Status: st, Node: node, NextNode: next}
	}
	cases := []struct {
		name          string
		cp            *engine.Checkpoint
		status, stage string
	}{
		{"기록 없음", nil, "pending", "queued"},
		{"입력 확인 뒤 팀으로", cp(engine.StatusRunning, "main_supervisor", "teams"), "running", "review"},
		{"병렬 갈래 하나가 끝남", cp(engine.StatusRunning, "teams/verify_team", "teams"), "running", "review"},
		{"재심의", cp(engine.StatusRunning, "main_supervisor", "debate_retry"), "running", "review"},
		{"팀이 끝남", cp(engine.StatusRunning, "teams", "consensus"), "running", "consensus"},
		{"합의 실패로 되돌아감", cp(engine.StatusRunning, "consensus", "main_supervisor"), "running", "intake"},
		{"합의 끝", cp(engine.StatusRunning, "consensus", "publish_notion"), "running", "publish"},
		{"끝", cp(engine.StatusDone, "publish_notion", ""), "done", "done"},
		{"실패", cp(engine.StatusFailed, "teams", "teams"), "failed", "failed"},
	}
	for _, c := range cases {
		if s, st := progress(c.cp); s != c.status || st != c.stage {
			t.Errorf("%s: %s/%s (want %s/%s)", c.name, s, st, c.status, c.stage)
		}
	}
}

// ---- 영속화: 서버를 다시 켜도 같은 Store 면 이어진다 ----

func TestRestartKeepsSubmissionsWhenStoreSurvives(t *testing.T) {
	e := newEnv(t, fakeLlm{}, withStaff)
	rc := submitOK(t, e)
	waitDone(t, e)

	s2 := New(e.srv.cfg) // 같은 Store, 같은 Saver. 새 서버 프로세스를 흉내 낸다
	h2 := s2.Handler()
	if rec := get(h2, rc.ThreadID, rc.AccessCode); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "합격") {
		t.Fatalf("재시작 뒤 조회: %d %s", rec.Code, rec.Body)
	}
	if rec := get(h2, rc.ThreadID, "틀림"); rec.Code != http.StatusNotFound {
		t.Errorf("재시작 뒤 틀린 코드: %d", rec.Code)
	}
	dupContent := "재시작 중복 확인"
	first := post(e.h, "a.txt", dupContent, "백엔드")
	waitDone(t, e)
	if dup := post(h2, "a.txt", dupContent, "백엔드"); dup.Code != http.StatusConflict || idOf(t, dup) != idOf(t, first) {
		t.Errorf("재시작 뒤 중복: %d %s", dup.Code, dup.Body)
	}
	if rec := staffGet(h2, "/v1/staff/submissions", staffToken, ""); !strings.Contains(rec.Body.String(), rc.ThreadID) {
		t.Errorf("재시작 뒤 목록: %s", rec.Body)
	}
	waitDoneServer(t, s2)
}

func waitDoneServer(t *testing.T, s *Server) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.Wait(ctx); err != nil {
		t.Fatal(err)
	}
}

// ---- 접수 도중 저장소가 실패하면 되돌린다 ----

type flakyStore struct {
	*MemoryStore
	failAdd, failReserve bool
}

func (f *flakyStore) Add(ctx context.Context, s domain.Submission) error {
	if f.failAdd {
		return errors.New("add 실패(시험)")
	}
	return f.MemoryStore.Add(ctx, s)
}

func (f *flakyStore) Reserve(ctx context.Context, key, id, stale string) (string, error) {
	if f.failReserve {
		return "", errors.New("reserve 실패(시험)")
	}
	return f.MemoryStore.Reserve(ctx, key, id, stale)
}

func TestAddFailureRollsBack(t *testing.T) {
	fs := &flakyStore{MemoryStore: NewMemoryStore(), failAdd: true}
	e := newEnv(t, fakeLlm{}, func(c *Config) { c.Store = fs; c.MaxRuns = 1 })
	if rec := post(e.h, "a.txt", "내용", "백엔드"); rec.Code != http.StatusInternalServerError {
		t.Fatalf("Add 실패: %d %s", rec.Code, rec.Body)
	}
	if n := fileCount(t, e.upload); n != 0 {
		t.Errorf("기록에 실패했는데 파일이 남았다: %d개", n)
	}
	fs.failAdd = false
	// 키와 자리가 놓였어야 같은 파일이 다시 접수된다
	if rec := post(e.h, "a.txt", "내용", "백엔드"); rec.Code != http.StatusAccepted {
		t.Fatalf("되돌린 뒤 재제출: %d %s", rec.Code, rec.Body)
	}
	waitDone(t, e)
}

func TestReserveFailureFreesSlot(t *testing.T) {
	fs := &flakyStore{MemoryStore: NewMemoryStore(), failReserve: true}
	e := newEnv(t, fakeLlm{}, func(c *Config) { c.Store = fs; c.MaxRuns = 1 })
	if rec := post(e.h, "a.txt", "내용", "백엔드"); rec.Code != http.StatusInternalServerError {
		t.Fatalf("Reserve 실패: %d %s", rec.Code, rec.Body)
	}
	fs.failReserve = false
	if rec := post(e.h, "a.txt", "내용", "백엔드"); rec.Code != http.StatusAccepted {
		t.Fatalf("자리가 안 돌아왔다: %d %s", rec.Code, rec.Body)
	}
	waitDone(t, e)
}

// ---- 진짜 Postgres 로 접수부터 재시작 뒤 조회까지 ----

func TestAPIWithPostgresStore(t *testing.T) {
	ps, db := newPostgresStore(t)
	e := newEnv(t, fakeLlm{}, withStaff, func(c *Config) { c.Store = ps })
	rc := submitOK(t, e)
	waitDone(t, e)
	if rec := get(e.h, rc.ThreadID, rc.AccessCode); rec.Code != http.StatusOK {
		t.Fatalf("조회: %d %s", rec.Code, rec.Body)
	}
	// 재시작: 새 연결, 새 Store 객체, 새 Server. 남는 것은 DB 뿐이다
	cfg := e.srv.cfg
	cfg.Store = NewPostgresStore(db)
	h2 := New(cfg).Handler()
	if rec := get(h2, rc.ThreadID, rc.AccessCode); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "합격") {
		t.Fatalf("재시작 뒤 조회: %d %s", rec.Code, rec.Body)
	}
	if rec := get(h2, rc.ThreadID, "틀림"); rec.Code != http.StatusNotFound {
		t.Errorf("재시작 뒤 틀린 코드: %d", rec.Code)
	}
	if rec := staffGet(h2, "/v1/staff/submissions", staffToken, ""); !strings.Contains(rec.Body.String(), rc.ThreadID) {
		t.Errorf("재시작 뒤 목록: %s", rec.Body)
	}
	first := post(e.h, "a.txt", "중복 확인용", "백엔드")
	waitDone(t, e)
	if dup := post(h2, "a.txt", "중복 확인용", "백엔드"); dup.Code != http.StatusConflict || idOf(t, dup) != idOf(t, first) {
		t.Errorf("재시작 뒤 중복: %d %s", dup.Code, dup.Body)
	}
}

func TestDetailShowsBranchThatFinishedFirst(t *testing.T) {
	e := newEnv(t, fakeLlm{}, withStaff)
	ctx := context.Background()
	const id = "id-branch"
	if err := e.srv.store.Add(ctx, domain.Submission{ID: id, Role: "백엔드", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	entry, _ := json.Marshal(screening.CandidateScreeningState{ThreadID: id, TargetRole: "백엔드"})
	patch, _ := json.Marshal(screening.CandidateScreeningState{ApplicantName: "김하늘", YearsOfExp: 5})
	e.saver.Save(ctx, engine.Checkpoint{ThreadID: id, Step: 1, Node: "main_supervisor", NextNode: "teams", Status: engine.StatusRunning, State: entry})
	e.saver.Save(ctx, engine.Checkpoint{ThreadID: id, Step: 2, Node: "teams/verify_team", NextNode: "teams", Status: engine.StatusRunning, State: entry, Patch: patch})

	var d staffDetail
	rec := staffGet(e.h, "/v1/staff/submissions/"+id, staffToken, "")
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if !d.InTeams || d.Stage != "review" || len(d.BranchesDone) != 1 || d.BranchesDone[0] != "verify_team" || d.ApplicantName != "김하늘" || d.YearsOfExp != 5 {
		t.Fatalf("먼저 끝난 갈래가 보여야 한다: %+v", d)
	}
	// 목록에도 이름이 바로 보인다
	if rec := staffGet(e.h, "/v1/staff/submissions", staffToken, ""); !strings.Contains(rec.Body.String(), "김하늘") {
		t.Errorf("목록: %s", rec.Body)
	}
	// 갈래 기록이 아닌 마지막 기록이면 합치지 않는다
	e.saver.Save(ctx, engine.Checkpoint{ThreadID: id, Step: 3, Node: "teams", NextNode: "consensus", Status: engine.StatusRunning, State: entry})
	rec = staffGet(e.h, "/v1/staff/submissions/"+id, staffToken, "")
	var d2 staffDetail
	json.Unmarshal(rec.Body.Bytes(), &d2)
	if len(d2.BranchesDone) != 0 {
		t.Errorf("묶음이 끝났으면 갈래 목록은 비어야 한다: %+v", d2.BranchesDone)
	}
}

func TestStaffLinks(t *testing.T) {
	e := newEnv(t, fakeLlm{}, withStaff, func(c *Config) { c.NotionDBURL = "https://www.notion.so/abc" })
	if rec := staffGet(e.h, "/v1/staff/links", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("토큰 없이: %d", rec.Code)
	}
	rec := staffGet(e.h, "/v1/staff/links", staffToken, "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "https://www.notion.so/abc") {
		t.Fatalf("링크: %d %s", rec.Code, rec.Body)
	}
}
