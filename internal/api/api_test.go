package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"encoding/json"

	"hrscreener/internal/engine"
	"hrscreener/internal/llm"
	"hrscreener/internal/publish"
	"hrscreener/internal/screening"
	"hrscreener/internal/source"
)

// fakeLlm 은 시스템 프롬프트 첫머리의 역할에 맞는 고정 답을 매번 돌려준다.
type fakeLlm struct{}

func (fakeLlm) Chat(_ context.Context, msgs []llm.Message) (llm.Response, error) {
	replies := map[string]string{
		"당신은 채용 서류 검증 담당자": `{"name":"김하늘","years_of_exp":5,"desired_salary_man_won":6500,"education":"학사","job_changes":2,"skills":["Go"]}`,
		"당신은 실무 기술 리드":     `{"score":4,"comment":"좋음","concerns":[]}`,
		"당신은 HR 담당관":       `{"score":4,"comment":"좋음","concerns":[]}`,
		"당신은 심사 합의 담당자":    `{"is_consensus":true,"final_decision":"합격","conflict_reasons":[],"interview_questions":["q1","q2","q3"]}`,
	}
	for start, r := range replies {
		if strings.HasPrefix(msgs[0].Content, start) {
			return llm.Response{Text: r, Model: "fake"}, nil
		}
	}
	return llm.Response{}, os.ErrNotExist
}

var seq atomic.Int64

type env struct {
	srv    *Server
	h      http.Handler
	upload string
	saver  *engine.MemorySaver
}

func newEnv(t *testing.T, l llm.Llm, opts ...func(*Config)) *env {
	t.Helper()
	upload := t.TempDir()
	saver := engine.NewMemorySaver()
	g, err := screening.NewGraph(screening.Deps{
		Llm:       l,
		Source:    source.Local{Root: upload},
		Publisher: publish.File{Dir: t.TempDir()},
	}).Compile(saver)
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Graph: g, Saver: saver, UploadDir: upload, RunTimeout: 10 * time.Second, MaxRuns: 50, SubmitsPerMin: 1000}
	for _, o := range opts {
		o(&cfg)
	}
	s := New(cfg)
	return &env{srv: s, h: s.Handler(), upload: upload, saver: saver}
}

func post(h http.Handler, filename, content, role string) *httptest.ResponseRecorder {
	return postFrom(h, "192.0.2.1:1234", filename, content, role)
}

func postFrom(h http.Handler, addr, filename, content, role string) *httptest.ResponseRecorder {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if role != "" {
		mw.WriteField("target_role", role)
	}
	if filename != "" {
		fw, _ := mw.CreateFormFile("file", filename)
		fw.Write([]byte(content))
	}
	mw.Close()
	req := httptest.NewRequest("POST", "/v1/candidate/screen", &body)
	req.RemoteAddr = addr
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func get(h http.Handler, id, code string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", "/v1/candidate/"+id+"/dossier", nil)
	if code != "" {
		req.Header.Set("X-Access-Code", code)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

type receipt struct {
	ThreadID   string `json:"thread_id"`
	AccessCode string `json:"access_code"`
}

func submitOK(t *testing.T, e *env) receipt {
	t.Helper()
	rec := post(e.h, "이력서.txt", fmt.Sprintf("김하늘 백엔드 5년 #%d", seq.Add(1)), "백엔드 개발자") // 내용이 매번 달라야 중복으로 안 걸린다
	if rec.Code != http.StatusAccepted {
		t.Fatalf("접수: %d %s", rec.Code, rec.Body)
	}
	var rc receipt
	if err := json.Unmarshal(rec.Body.Bytes(), &rc); err != nil || len(rc.ThreadID) != 32 || len(rc.AccessCode) != 32 {
		t.Fatalf("영수증: %q %v", rec.Body, err)
	}
	return rc
}

func waitDone(t *testing.T, e *env) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := e.srv.Wait(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestSubmitAndFetch(t *testing.T) {
	e := newEnv(t, fakeLlm{})
	rc := submitOK(t, e)
	waitDone(t, e)

	rec := get(e.h, rc.ThreadID, rc.AccessCode)
	if rec.Code != http.StatusOK {
		t.Fatalf("조회: %d %s", rec.Code, rec.Body)
	}
	var v dossierView
	json.Unmarshal(rec.Body.Bytes(), &v)
	if v.Status != "done" || v.FinalDecision != "합격" || v.IsConsensus == nil || !*v.IsConsensus {
		t.Fatalf("결과: %+v", v)
	}
	// 서버가 정한 파일 이름으로 저장되고, 올린 이름은 쓰이지 않는다
	if _, err := os.Stat(filepath.Join(e.upload, rc.ThreadID+".txt")); err != nil {
		t.Errorf("저장된 파일이 없다: %v", err)
	}
	// 조회 응답에 개인정보나 서버 경로가 없다
	for _, bad := range []string{"김하늘", e.upload, "notion_url", "resume"} {
		if strings.Contains(rec.Body.String(), bad) {
			t.Errorf("응답에 %q 가 들어 있다: %s", bad, rec.Body)
		}
	}
}

func TestWrongCodeAndUnknownIDLookTheSame(t *testing.T) {
	e := newEnv(t, fakeLlm{})
	rc := submitOK(t, e)
	waitDone(t, e)
	a := get(e.h, rc.ThreadID, "틀린코드")
	b := get(e.h, "없는id", "아무거나")
	c := get(e.h, rc.ThreadID, "")
	for _, r := range []*httptest.ResponseRecorder{a, b, c} {
		if r.Code != http.StatusNotFound {
			t.Errorf("상태 %d (404 여야 함): %s", r.Code, r.Body)
		}
	}
	if a.Body.String() != b.Body.String() {
		t.Errorf("응답이 다르다: %q vs %q", a.Body, b.Body)
	}
}

func TestCodeNotStoredInPlaintext(t *testing.T) {
	e := newEnv(t, fakeLlm{})
	rc := submitOK(t, e)
	waitDone(t, e)
	sub, err := e.srv.store.Get(context.Background(), rc.ThreadID)
	if err != nil || sub == nil {
		t.Fatalf("접수 기록: %v %v", sub, err)
	}
	sum := sha256.Sum256([]byte(rc.AccessCode))
	if sub.CodeHash == rc.AccessCode || sub.CodeHash != hex.EncodeToString(sum[:]) {
		t.Fatalf("저장된 값이 코드의 해시가 아니다: %q", sub.CodeHash)
	}
}

func TestUploadRejects(t *testing.T) {
	e := newEnv(t, fakeLlm{})
	big := strings.Repeat("a", maxUpload+1)
	cases := []struct {
		name, file, content, role string
		want                      int
	}{
		{"확장자", "a.exe", "hello", "백엔드", 400},
		{"확장자 없음", "a", "hello", "백엔드", 400},
		{"경로 이름도 확장자만 본다", "../../x.txt.exe", "hello", "백엔드", 400},
		{"파일 없음", "", "", "백엔드", 400},
		{"직무 없음", "a.txt", "hello", "", 400},
		{"직무 너무 김", "a.txt", "hello", strings.Repeat("가", 101), 400},
		{"빈 파일", "a.txt", "", "백엔드", 400},
		{"가짜 pdf", "a.pdf", "그냥 글자", "백엔드", 400},
		{"NUL 포함 txt", "a.txt", "ab\x00cd", "백엔드", 400},
		{"깨진 UTF-8 txt", "a.txt", "\xff\xfe\xfd", "백엔드", 400},
		{"너무 큼", "a.txt", big, "백엔드", 413},
	}
	for _, c := range cases {
		rec := post(e.h, c.file, c.content, c.role)
		if rec.Code != c.want {
			t.Errorf("%s: %d (want %d) %s", c.name, rec.Code, c.want, rec.Body)
		}
	}
	entries, _ := os.ReadDir(e.upload)
	if len(entries) != 0 {
		t.Errorf("거절된 요청이 파일을 남겼다: %v", entries)
	}
}

func TestPathLikeFilenameDoesNotEscape(t *testing.T) {
	e := newEnv(t, fakeLlm{})
	rec := post(e.h, "../../evil.txt", "hello", "백엔드")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	waitDone(t, e)
	if _, err := os.Stat(filepath.Join(e.upload, "..", "..", "evil.txt")); err == nil {
		t.Fatal("폴더 밖에 파일이 생겼다")
	}
	entries, _ := os.ReadDir(e.upload)
	if len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".txt") || len(entries[0].Name()) != 36 {
		t.Fatalf("업로드 폴더: %v", entries)
	}
}

func TestPendingRunningFailed(t *testing.T) {
	// 실패: LLM 이 늘 에러
	e := newEnv(t, llm.NewMock())
	rc := submitOK(t, e)
	waitDone(t, e)
	rec := get(e.h, rc.ThreadID, rc.AccessCode)
	var v dossierView
	json.Unmarshal(rec.Body.Bytes(), &v)
	if rec.Code != 200 || v.Status != "failed" {
		t.Fatalf("실패 조회: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "mock") {
		t.Errorf("응답에 실패 원인이 샌다: %s", rec.Body)
	}

	// 진행 중: LLM 이 막혀 있는 동안 조회
	gate := make(chan struct{})
	e2 := newEnv(t, blockedLlm{gate})
	rc2 := submitOK(t, e2)
	rec = get(e2.h, rc2.ThreadID, rc2.AccessCode)
	if rec.Code != http.StatusAccepted {
		t.Errorf("진행 중 조회: %d %s", rec.Code, rec.Body)
	}
	close(gate)
	waitDone(t, e2)
}

type blockedLlm struct{ gate chan struct{} }

func (b blockedLlm) Chat(ctx context.Context, m []llm.Message) (llm.Response, error) {
	select {
	case <-b.gate:
	case <-ctx.Done():
		return llm.Response{}, ctx.Err()
	}
	return fakeLlm{}.Chat(ctx, m)
}

func TestIDsAreUnique(t *testing.T) {
	e := newEnv(t, fakeLlm{})
	seen := map[string]bool{}
	for range 20 {
		rc := submitOK(t, e)
		if seen[rc.ThreadID] {
			t.Fatal("접수 ID 가 겹쳤다")
		}
		seen[rc.ThreadID] = true
	}
	waitDone(t, e)
}

func TestWaitHonorsContext(t *testing.T) {
	gate := make(chan struct{})
	e := newEnv(t, blockedLlm{gate})
	submitOK(t, e)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	err := e.srv.Wait(ctx)
	cancel()
	if err == nil {
		t.Fatal("끝나지 않았는데 nil")
	}
	close(gate)
	waitDone(t, e) // 남은 심사가 끝나야 임시 폴더를 지울 수 있다
}

func TestPDFMagicAndRealPDF(t *testing.T) {
	e := newEnv(t, fakeLlm{})
	if rec := post(e.h, "a.pdf", "%PDX-1.4 가짜", "백엔드"); rec.Code != 400 {
		t.Errorf("앞부분이 비슷한 가짜 PDF: %d", rec.Code)
	}
	pdf, err := os.ReadFile("../../testdata/resumes/sample.pdf")
	if err != nil {
		t.Fatal(err)
	}
	rec := post(e.h, "이력서.PDF", string(pdf), "백엔드") // 대문자 확장자도 받는다
	if rec.Code != http.StatusAccepted {
		t.Fatalf("진짜 PDF: %d %s", rec.Code, rec.Body)
	}
	var rc receipt
	json.Unmarshal(rec.Body.Bytes(), &rc)
	waitDone(t, e)
	var v dossierView
	json.Unmarshal(get(e.h, rc.ThreadID, rc.AccessCode).Body.Bytes(), &v)
	if v.Status != "done" {
		t.Errorf("PDF 심사: %+v", v)
	}
}

// ---- U13b: 중복, 요청 제한, 동시 심사 수 ----

func fileCount(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func idOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var m map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	return m["thread_id"]
}

func TestDuplicateIsRejected(t *testing.T) {
	e := newEnv(t, fakeLlm{})
	first := post(e.h, "a.txt", "같은 내용", "백엔드")
	if first.Code != http.StatusAccepted {
		t.Fatal(first.Body)
	}
	waitDone(t, e) // 끝난 뒤에도 중복이다

	dup := post(e.h, "다른이름.txt", "같은 내용", "백엔드")
	if dup.Code != http.StatusConflict || idOf(t, dup) != idOf(t, first) {
		t.Fatalf("중복: %d %s", dup.Code, dup.Body)
	}
	if strings.Contains(dup.Body.String(), "access_code") {
		t.Errorf("중복 응답에 조회 코드가 있다: %s", dup.Body)
	}
	if n := fileCount(t, e.upload); n != 1 {
		t.Errorf("중복인데 파일이 %d개", n)
	}
	// 직무가 다르면 다른 심사다
	if rec := post(e.h, "a.txt", "같은 내용", "프론트엔드"); rec.Code != http.StatusAccepted {
		t.Errorf("다른 직무: %d %s", rec.Code, rec.Body)
	}
	waitDone(t, e)
}

func TestDedupeKeyBoundary(t *testing.T) {
	if dedupeKey("ab", []byte("c")) == dedupeKey("a", []byte("bc")) {
		t.Fatal("직무와 내용의 경계가 없다")
	}
}

type flakyLlm struct{ fail atomic.Bool }

func (f *flakyLlm) Chat(ctx context.Context, m []llm.Message) (llm.Response, error) {
	if f.fail.Load() {
		return llm.Response{}, os.ErrClosed
	}
	return fakeLlm{}.Chat(ctx, m)
}

func TestResubmitAfterFailure(t *testing.T) {
	l := &flakyLlm{}
	l.fail.Store(true)
	e := newEnv(t, l)
	first := post(e.h, "a.txt", "내용", "백엔드")
	waitDone(t, e)
	var rc receipt
	json.Unmarshal(first.Body.Bytes(), &rc)
	var v dossierView
	json.Unmarshal(get(e.h, rc.ThreadID, rc.AccessCode).Body.Bytes(), &v)
	if v.Status != "failed" {
		t.Fatalf("먼저 실패해야 한다: %+v", v)
	}

	l.fail.Store(false)
	second := post(e.h, "a.txt", "내용", "백엔드")
	if second.Code != http.StatusAccepted || idOf(t, second) == rc.ThreadID {
		t.Fatalf("실패 뒤 재제출: %d %s", second.Code, second.Body)
	}
	waitDone(t, e)
	// 이제 새 접수가 살아 있으므로 다시 내면 중복
	if third := post(e.h, "a.txt", "내용", "백엔드"); third.Code != http.StatusConflict || idOf(t, third) != idOf(t, second) {
		t.Fatalf("재제출 뒤 중복: %d %s", third.Code, third.Body)
	}
}

func TestConcurrentIdenticalUploadsAcceptOne(t *testing.T) {
	e := newEnv(t, fakeLlm{})
	const n = 20
	codes := make(chan int, n)
	ids := make(chan string, n)
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := post(e.h, "a.txt", "동시에 같은 내용", "백엔드")
			codes <- rec.Code
			ids <- idOf(t, rec)
		}()
	}
	wg.Wait()
	close(codes)
	close(ids)
	accepted := 0
	for c := range codes {
		switch c {
		case http.StatusAccepted:
			accepted++
		case http.StatusConflict:
		default:
			t.Errorf("뜻밖의 상태 %d", c)
		}
	}
	if accepted != 1 {
		t.Fatalf("%d 건이 접수됐다 (1건이어야 함)", accepted)
	}
	seen := map[string]bool{}
	for id := range ids {
		seen[id] = true
	}
	if len(seen) != 1 {
		t.Errorf("응답의 접수 ID 가 여러 개: %v", seen)
	}
	waitDone(t, e)
	if n := len(e.srv.slots); n != 0 { // 경합에서 진 요청이 자리를 안 돌려주면 여기서 드러난다 (경합이 일어났을 때만)
		t.Errorf("자리 %d 개가 안 돌아왔다", n)
	}
	if n := fileCount(t, e.upload); n != 1 {
		t.Errorf("파일 %d개", n)
	}
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func TestRateLimitPerIP(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	e := newEnv(t, fakeLlm{}, func(c *Config) { c.SubmitsPerMin = 3; c.Now = clk.Now })
	send := func(addr, content string) *httptest.ResponseRecorder {
		return postFrom(e.h, addr, "a.txt", content, "백엔드")
	}
	for i := range 3 {
		if rec := send("10.0.0.1:1111", fmt.Sprint("내용", i)); rec.Code != http.StatusAccepted {
			t.Fatalf("%d 번째: %d %s", i, rec.Code, rec.Body)
		}
	}
	rec := send("10.0.0.1:2222", "내용4") // 같은 IP, 다른 포트
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("4번째: %d %s", rec.Code, rec.Body)
	}
	if ra, err := strconv.Atoi(rec.Header().Get("Retry-After")); err != nil || ra < 1 || ra > 61 {
		t.Errorf("Retry-After = %q", rec.Header().Get("Retry-After"))
	}
	waitDone(t, e)
	if n := fileCount(t, e.upload); n != 3 {
		t.Errorf("거절된 요청이 파일을 남겼다: %d개", n)
	}
	if rec := send("10.0.0.2:1111", "내용5"); rec.Code != http.StatusAccepted {
		t.Errorf("다른 IP 는 막히면 안 된다: %d", rec.Code)
	}
	clk.Advance(61 * time.Second)
	if rec := send("10.0.0.1:3333", "내용6"); rec.Code != http.StatusAccepted {
		t.Errorf("창이 지나면 다시 가능해야 한다: %d %s", rec.Code, rec.Body)
	}
	waitDone(t, e)
}

func TestMaxRunsRejectsWith503AndFreesSlot(t *testing.T) {
	gate := make(chan struct{})
	e := newEnv(t, blockedLlm{gate}, func(c *Config) { c.MaxRuns = 2 })
	a := post(e.h, "a.txt", "내용A", "백엔드")
	post(e.h, "b.txt", "내용B", "백엔드")
	rec := post(e.h, "c.txt", "내용C", "백엔드")
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "30" {
		t.Fatalf("세 번째: %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	if n := fileCount(t, e.upload); n != 2 {
		t.Errorf("거절된 요청이 파일을 남겼다: %d개", n)
	}
	// 자리가 없어도 중복은 자리를 쓰지 않으므로 409
	if dup := post(e.h, "a.txt", "내용A", "백엔드"); dup.Code != http.StatusConflict || idOf(t, dup) != idOf(t, a) {
		t.Errorf("가득 찼을 때 중복: %d %s", dup.Code, dup.Body)
	}
	close(gate)
	waitDone(t, e)
	// 끝났으니 자리가 비었다. 처음 거절된 내용도 이제 접수된다(거절된 것은 기억하지 않는다)
	if rec := post(e.h, "c.txt", "내용C", "백엔드"); rec.Code != http.StatusAccepted {
		t.Errorf("자리가 비었는데 거절: %d %s", rec.Code, rec.Body)
	}
	waitDone(t, e)
}

func TestFailedRunFreesSlot(t *testing.T) {
	e := newEnv(t, llm.NewMock(), func(c *Config) { c.MaxRuns = 1 })
	post(e.h, "a.txt", "내용A", "백엔드")
	waitDone(t, e)
	if rec := post(e.h, "b.txt", "내용B", "백엔드"); rec.Code != http.StatusAccepted {
		t.Fatalf("실패한 심사가 자리를 안 돌려줬다: %d %s", rec.Code, rec.Body)
	}
	waitDone(t, e)
}

func TestLimiterPrunesOldKeys(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	l := newLimiter(1, time.Minute, clk.Now)
	l.maxKeys = 2
	for i := range 5 {
		l.allow(fmt.Sprint("ip", i))
	}
	clk.Advance(2 * time.Minute)
	l.allow("new")
	if len(l.hits) != 1 {
		t.Fatalf("지난 창이 안 지워졌다: %d", len(l.hits))
	}
}

func TestSaveFailureLeavesNoTrace(t *testing.T) {
	e := newEnv(t, fakeLlm{}, func(c *Config) { c.MaxRuns = 1 })
	os.RemoveAll(e.upload) // 저장이 실패하게 폴더를 없앤다
	if rec := post(e.h, "a.txt", "내용", "백엔드"); rec.Code != http.StatusInternalServerError {
		t.Fatalf("저장 실패: %d %s", rec.Code, rec.Body)
	}
	if err := os.Mkdir(e.upload, 0o700); err != nil {
		t.Fatal(err)
	}
	// 같은 파일을 다시 내면 중복도, 자리 부족도 아니어야 한다
	if rec := post(e.h, "a.txt", "내용", "백엔드"); rec.Code != http.StatusAccepted {
		t.Fatalf("저장 실패 뒤 재제출: %d %s", rec.Code, rec.Body)
	}
	waitDone(t, e)
}
