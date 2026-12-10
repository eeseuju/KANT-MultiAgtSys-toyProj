package api

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"hrscreener/internal/llm"
)

const testJD = "필수: Go 3년 이상, 장애 대응 경험. 우대: Kubernetes."

// recLlm 은 fakeLlm 처럼 답하면서 받은 메시지를 기록한다. 심사가 동시에 부르므로 잠근다.
type recLlm struct {
	mu   sync.Mutex
	msgs [][]llm.Message
}

func (r *recLlm) Chat(ctx context.Context, m []llm.Message) (llm.Response, error) {
	r.mu.Lock()
	r.msgs = append(r.msgs, append([]llm.Message(nil), m...))
	r.mu.Unlock()
	return fakeLlm{}.Chat(ctx, m)
}

// users 는 시스템 프롬프트가 prefix 로 시작하는 호출들의 사용자 메시지다.
func (r *recLlm) users(prefix string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, m := range r.msgs {
		if strings.HasPrefix(m[0].Content, prefix) {
			out = append(out, m[1].Content)
		}
	}
	return out
}

func postJSON(h http.Handler, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func createJobOK(t *testing.T, e *env, title, desc string) string {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"title": title, "description": desc})
	rec := postJSON(e.h, "/v1/staff/jobs", staffToken, string(b))
	if rec.Code != http.StatusCreated {
		t.Fatalf("공고 등록: %d %s", rec.Code, rec.Body)
	}
	id := idKey(t, rec, "job_id")
	if len(id) != 16 {
		t.Fatalf("공고 ID: %q", id)
	}
	return id
}

func idKey(t *testing.T, rec *httptest.ResponseRecorder, key string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	s, _ := m[key].(string)
	return s
}

// postFields 는 임의의 폼 항목과 파일 하나를 multipart 로 보낸다.
func postFields(h http.Handler, fields map[string]string, filename, content string) *httptest.ResponseRecorder {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	fw, _ := mw.CreateFormFile("file", filename)
	fw.Write([]byte(content))
	mw.Close()
	req := httptest.NewRequest("POST", "/v1/candidate/screen", &body)
	req.RemoteAddr = "192.0.2.1:1234"
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestJobCreateAuthAndValidation(t *testing.T) {
	// 토큰을 안 정했으면 경로가 없다
	off := newEnv(t, fakeLlm{})
	if rec := postJSON(off.h, "/v1/staff/jobs", staffToken, `{"title":"a","description":"b"}`); rec.Code != http.StatusNotFound {
		t.Errorf("토큰 없는 서버: %d", rec.Code)
	}

	e := newEnv(t, fakeLlm{}, withStaff)
	if rec := postJSON(e.h, "/v1/staff/jobs", "", `{"title":"a","description":"b"}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("인증 없음: %d", rec.Code)
	}
	if rec := postJSON(e.h, "/v1/staff/jobs", "wrong-token", `{"title":"a","description":"b"}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("틀린 토큰: %d", rec.Code)
	}
	title100, desc8000 := strings.Repeat("가", 100), strings.Repeat("나", 8000)
	cases := []struct {
		name, body string
		want       int
	}{
		{"정상", `{"title":"백엔드 개발자","description":"요건"}`, 201},
		{"경계 100자, 8000자", `{"title":"` + title100 + `","description":"` + desc8000 + `"}`, 201},
		{"제목 101자", `{"title":"` + title100 + `가","description":"x"}`, 400},
		{"본문 8001자", `{"title":"t","description":"` + desc8000 + `나"}`, 400},
		{"제목 없음", `{"description":"x"}`, 400},
		{"제목 공백뿐", `{"title":"   ","description":"x"}`, 400},
		{"본문 없음", `{"title":"t"}`, 400},
		{"JSON 아님", `제목: a`, 400},
		{"깨진 UTF-8", "{\"title\":\"\xff\xfe\",\"description\":\"d\"}", 400},
		{"모르는 필드", `{"title":"t","description":"d","titel":"x"}`, 400},
		{"너무 큼", `{"title":"t","description":"` + strings.Repeat("a", 70<<10) + `"}`, 413},
	}
	for _, c := range cases {
		if rec := postJSON(e.h, "/v1/staff/jobs", staffToken, c.body); rec.Code != c.want {
			t.Errorf("%s: %d (want %d) %.100s", c.name, rec.Code, c.want, rec.Body)
		}
	}
	jobs, _ := e.srv.store.ListJobs(context.Background(), 100)
	if len(jobs) != 2 {
		t.Errorf("거절된 요청이 공고를 남겼다: %d건 (2건이어야 함)", len(jobs))
	}
}

func putJSON(h http.Handler, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("PUT", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestJobUpdate(t *testing.T) {
	off := newEnv(t, fakeLlm{})
	if rec := putJSON(off.h, "/v1/staff/jobs/x", staffToken, `{"title":"a","description":"b"}`); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("토큰 없는 서버: %d", rec.Code)
	}
	e := newEnv(t, fakeLlm{}, withStaff)
	id := createJobOK(t, e, "백엔드 개발자", testJD)
	body := `{"title":"백엔드 엔지니어","description":"필수: Go 5년"}`
	if rec := putJSON(e.h, "/v1/staff/jobs/"+id, "", body); rec.Code != http.StatusUnauthorized {
		t.Errorf("인증 없음: %d", rec.Code)
	}
	if rec := putJSON(e.h, "/v1/staff/jobs/"+id, "wrong-token", body); rec.Code != http.StatusUnauthorized {
		t.Errorf("틀린 토큰: %d", rec.Code)
	}
	if rec := putJSON(e.h, "/v1/staff/jobs/"+id, staffToken, `{"title":"","description":"x"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("빈 제목: %d", rec.Code)
	}
	if rec := putJSON(e.h, "/v1/staff/jobs/없는id", staffToken, body); rec.Code != http.StatusNotFound {
		t.Errorf("없는 공고: %d", rec.Code)
	}
	if one, _ := e.srv.store.GetJob(context.Background(), id); one.Title != "백엔드 개발자" || one.Description != testJD {
		t.Fatalf("거절된 요청이 공고를 바꿨다: %+v", one)
	}
	if rec := putJSON(e.h, "/v1/staff/jobs/"+id, staffToken, body); rec.Code != http.StatusNoContent {
		t.Fatalf("수정: %d %s", rec.Code, rec.Body)
	}
	rec := staffGet(e.h, "/v1/jobs/"+id, "", "")
	var one jobView
	json.Unmarshal(rec.Body.Bytes(), &one)
	if one.Title != "백엔드 엔지니어" || one.Description != "필수: Go 5년" {
		t.Errorf("수정 뒤 조회: %+v", one)
	}
}

func TestStaffListFilterByJob(t *testing.T) {
	e := newEnv(t, fakeLlm{}, withStaff)
	a, b := createJobOK(t, e, "백엔드 개발자", testJD), createJobOK(t, e, "데이터 엔지니어", "필수: SQL")
	ra := postFields(e.h, map[string]string{"job_id": a}, "a.txt", "김하늘 이력서 a")
	rb := postFields(e.h, map[string]string{"job_id": b}, "b.txt", "이서연 이력서 b")
	if ra.Code != http.StatusAccepted || rb.Code != http.StatusAccepted {
		t.Fatalf("접수: %d %d %s %s", ra.Code, rb.Code, ra.Body, rb.Body)
	}
	idA, idB := idKey(t, ra, "thread_id"), idKey(t, rb, "thread_id")
	waitDone(t, e)

	list := func(q string) string { return staffGet(e.h, "/v1/staff/submissions"+q, staffToken, "").Body.String() }
	if got := list("?job_id=" + a); !strings.Contains(got, idA) || strings.Contains(got, idB) {
		t.Errorf("job_id=a: %s", got)
	}
	if got := list("?job_id=" + b); !strings.Contains(got, idB) || strings.Contains(got, idA) {
		t.Errorf("job_id=b: %s", got)
	}
	if got := list(""); !strings.Contains(got, idA) || !strings.Contains(got, idB) {
		t.Errorf("거르지 않으면 둘 다: %s", got)
	}
	if got := list("?job_id=없는id"); !strings.Contains(got, `"submissions":[]`) {
		t.Errorf("없는 공고는 빈 목록이어야 한다: %s", got)
	}
}

func TestJobsArePublicAndListHasNoBody(t *testing.T) {
	e := newEnv(t, fakeLlm{}, withStaff)
	a := createJobOK(t, e, "백엔드 개발자", testJD)
	b := createJobOK(t, e, "데이터 엔지니어", "필수: SQL")

	rec := staffGet(e.h, "/v1/jobs", "", "") // 토큰 없이
	var list struct {
		Jobs []jobView `json:"jobs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != 200 || len(list.Jobs) != 2 {
		t.Fatalf("목록: %d %v %s", rec.Code, err, rec.Body)
	}
	if list.Jobs[0].ID != b || list.Jobs[1].ID != a {
		t.Errorf("최근 것이 먼저여야 한다: %+v", list.Jobs)
	}
	if strings.Contains(rec.Body.String(), "Kubernetes") || strings.Contains(rec.Body.String(), "description") {
		t.Errorf("목록에 본문이 있다: %s", rec.Body)
	}
	rec = staffGet(e.h, "/v1/jobs/"+a, "", "")
	var one jobView
	json.Unmarshal(rec.Body.Bytes(), &one)
	if rec.Code != 200 || one.Title != "백엔드 개발자" || one.Description != testJD {
		t.Errorf("상세: %d %+v", rec.Code, one)
	}
	if rec := staffGet(e.h, "/v1/jobs/없는id", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("없는 공고: %d", rec.Code)
	}
	if rec := staffGet(e.h, "/v1/jobs?limit=0", "", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("limit=0: %d", rec.Code)
	}
	if rec := staffGet(e.h, "/v1/jobs?limit=1", "", ""); strings.Contains(rec.Body.String(), a) {
		t.Errorf("limit=1 인데 둘 다 나온다: %s", rec.Body)
	}
}

func TestSubmitWithJobSendsJDToReviewersNotExtractor(t *testing.T) {
	rl := &recLlm{}
	e := newEnv(t, rl, withStaff)
	jobID := createJobOK(t, e, "백엔드 개발자", testJD)

	// target_role 을 같이 보내도 공고의 제목이 이긴다
	rec := postFields(e.h, map[string]string{"job_id": jobID, "target_role": "엉뚱한 직무"}, "a.txt", "김하늘 이력서")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("접수: %d %s", rec.Code, rec.Body)
	}
	var rc receipt
	json.Unmarshal(rec.Body.Bytes(), &rc)
	waitDone(t, e)

	for _, who := range []string{"당신은 실무 기술 리드", "당신은 HR 담당관", "당신은 심사 합의 담당자"} {
		us := rl.users(who)
		if len(us) == 0 {
			t.Fatalf("%s 호출이 없다", who)
		}
		for _, u := range us {
			if !strings.Contains(u, testJD) {
				t.Errorf("%s 입력에 공고가 없다: %.80q", who, u)
			}
		}
	}
	for _, u := range rl.users("당신은 채용 서류 검증 담당자") {
		if strings.Contains(u, "Kubernetes") {
			t.Errorf("사실 추출에 공고가 갔다: %.80q", u)
		}
	}
	for _, u := range rl.users("당신은 실무 기술 리드") {
		if !strings.Contains(u, "지원 직무: 백엔드 개발자") || strings.Contains(u, "엉뚱한 직무") {
			t.Errorf("직무가 공고 제목이어야 한다: %.80q", u)
		}
	}

	// 담당자는 어떤 공고였는지 보고, 지원자는 공고 본문을 응답에서 받지 않는다
	var d staffDetail
	json.Unmarshal(staffGet(e.h, "/v1/staff/submissions/"+rc.ThreadID, staffToken, "").Body.Bytes(), &d)
	if d.Role != "백엔드 개발자" || d.JobID != jobID {
		t.Errorf("상세: role=%q job_id=%q", d.Role, d.JobID)
	}
	if body := get(e.h, rc.ThreadID, rc.AccessCode).Body.String(); strings.Contains(body, "Kubernetes") || strings.Contains(body, jobID) {
		t.Errorf("지원자 응답에 공고 정보가 있다: %s", body)
	}
}

func TestSubmitWithoutJobHasNoJDInPrompts(t *testing.T) {
	rl := &recLlm{}
	e := newEnv(t, rl)
	submitOK(t, e)
	waitDone(t, e)
	for _, who := range []string{"당신은 실무 기술 리드", "당신은 HR 담당관", "당신은 심사 합의 담당자"} {
		for _, u := range rl.users(who) {
			if strings.Contains(u, "채용 공고") {
				t.Errorf("공고 없이 냈는데 %s 입력에 공고 표시가 있다", who)
			}
		}
	}
}

func TestSubmitWithUnknownJobIsRejected(t *testing.T) {
	e := newEnv(t, fakeLlm{}, withStaff, func(c *Config) { c.MaxRuns = 1 })
	rec := postFields(e.h, map[string]string{"job_id": "없는공고"}, "a.txt", "내용")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("없는 공고: %d %s", rec.Code, rec.Body)
	}
	if n := fileCount(t, e.upload); n != 0 {
		t.Errorf("거절됐는데 파일이 남았다: %d개", n)
	}
	// 깨진 UTF-8 직무 이름은 거절한다 (그대로 저장되면 글자가 깨진다)
	if rec := postFields(e.h, map[string]string{"target_role": "\xff\xfe"}, "a.txt", "내용"); rec.Code != http.StatusBadRequest {
		t.Errorf("깨진 직무 이름: %d", rec.Code)
	}
	// 직무 이름도 공고도 없으면 예전처럼 400
	if rec := postFields(e.h, map[string]string{}, "a.txt", "내용"); rec.Code != http.StatusBadRequest {
		t.Errorf("직무도 공고도 없음: %d", rec.Code)
	}
}

func TestDedupeIsPerJob(t *testing.T) {
	e := newEnv(t, fakeLlm{}, withStaff)
	a := createJobOK(t, e, "백엔드 개발자", testJD)
	b := createJobOK(t, e, "백엔드 개발자", "다른 요건") // 제목은 같아도 다른 공고
	first := postFields(e.h, map[string]string{"job_id": a}, "a.txt", "같은 파일")
	if first.Code != http.StatusAccepted {
		t.Fatal(first.Body)
	}
	if dup := postFields(e.h, map[string]string{"job_id": a}, "a.txt", "같은 파일"); dup.Code != http.StatusConflict || idOf(t, dup) != idOf(t, first) {
		t.Errorf("같은 공고에 같은 파일: %d %s", dup.Code, dup.Body)
	}
	if rec := postFields(e.h, map[string]string{"job_id": b}, "a.txt", "같은 파일"); rec.Code != http.StatusAccepted {
		t.Errorf("다른 공고에 같은 파일: %d %s", rec.Code, rec.Body)
	}
	// 공고 없이 직무 이름만 같은 글자로 적은 접수는 또 다른 것이다
	if rec := postFields(e.h, map[string]string{"target_role": "백엔드 개발자"}, "a.txt", "같은 파일"); rec.Code != http.StatusAccepted {
		t.Errorf("공고 없는 접수: %d %s", rec.Code, rec.Body)
	}
	// 직무 이름을 일부러 "job:<공고 ID>" 처럼 적어도 공고 접수와 섞이지 않는다
	if rec := postFields(e.h, map[string]string{"target_role": "job:" + a}, "a.txt", "같은 파일"); rec.Code != http.StatusAccepted {
		t.Errorf("공고 ID 를 흉내 낸 직무 이름: %d %s", rec.Code, rec.Body)
	}
	waitDone(t, e)
}

// 연봉 검사 끄기는 담당자 토큰이 있을 때만 먹는다. 후보자 경로에서는 조용히 무시한다.
func TestSkipSalaryOnlyForStaff(t *testing.T) {
	for _, c := range []struct {
		token string
		want  string
	}{{staffToken, "검사기 비활성화"}, {"", "미확인"}} {
		e := newEnv(t, fakeLlm{}, withStaff)
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		mw.WriteField("target_role", "백엔드 개발자")
		mw.WriteField("skip_salary", "1")
		fw, _ := mw.CreateFormFile("file", "a.txt")
		fw.Write([]byte("김하늘 이력서"))
		mw.Close()
		req := httptest.NewRequest("POST", "/v1/candidate/screen", &body)
		req.RemoteAddr = "192.0.2.1:1234"
		req.Header.Set("Content-Type", mw.FormDataContentType())
		if c.token != "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("접수: %d %s", rec.Code, rec.Body)
		}
		var rc receipt
		json.Unmarshal(rec.Body.Bytes(), &rc)
		waitDone(t, e)
		var d staffDetail
		json.Unmarshal(staffGet(e.h, "/v1/staff/submissions/"+rc.ThreadID, staffToken, "").Body.Bytes(), &d)
		if s, _ := d.SalaryCheck.(string); !strings.Contains(s, c.want) {
			t.Errorf("토큰 %q: salary_check = %q, 기대 %q", c.token, s, c.want)
		}
	}
}
