// [표현·응용] Package api 는 지원자가 이력서를 제출하고 결과를 조회하는 HTTP 입구다.
package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"hrscreener/internal/domain"
	"hrscreener/internal/engine"
	"hrscreener/internal/screening"
)

const (
	maxUpload  = 5 << 20 // 이력서 파일 크기 상한 (5MB)
	maxRoleLen = 100     // 지원 직무 글자 수 상한
)

// Graph 는 컴파일된 심사 그래프다. 테스트에서는 같은 모양의 가짜를 넣을 수 있다.
type Graph = *engine.Compiled[screening.CandidateScreeningState]

// Config 는 서버를 만드는 데 필요한 것들.
type Config struct {
	Graph       Graph
	Saver       engine.Checkpointer // 그래프를 컴파일할 때 쓴 것과 같은 저장소
	UploadDir   string              // 올라온 이력서를 두는 폴더. source.Local 의 Root 와 같아야 한다
	Ctx         context.Context     // 심사 실행의 바탕 ctx (추적기가 붙어 있다). 요청 ctx 를 쓰면 응답과 함께 심사가 취소된다
	RunTimeout  time.Duration       // 심사 한 건의 제한 시간. 0 이면 5분
	Store       domain.Store        // 접수 기록과 중복 표. nil 이면 메모리(재시작하면 사라짐)
	StaffToken  string              // 담당자 API 의 토큰. 비면 담당자 API 는 꺼진다. 길이 검사는 부르는 쪽(main)에서 한다
	NotionDBURL string              // 화면에 걸어 줄 Notion DB 주소(https). 비면 링크를 안 보여 준다
	Drive       DriveReader         // 있으면 담당자가 Drive 파일을 이력서로 접수할 수 있다. nil 이면 그 입구는 501

	MaxRuns       int              // 동시에 심사할 수 있는 건수. 0이면 3
	SubmitsPerMin int              // IP 하나가 1분에 접수할 수 있는 횟수. 0이면 5
	Now           func() time.Time // 시계. nil 이면 time.Now
}

// Server 는 접수와 조회를 처리한다.
type Server struct {
	cfg Config
	wg  sync.WaitGroup

	limit *limiter
	slots chan struct{} // 동시 심사 자리. 접수 때 하나 채우고 심사가 끝나면 비운다

	store     domain.Store
	staffHash [sha256.Size]byte // 담당자 토큰의 해시. 토큰 원문은 들고 있지 않는다
	staffOn   bool
	authFail  *limiter // 담당자 토큰을 틀린 횟수(IP별)
}

// New 는 서버를 만든다.
func New(cfg Config) *Server {
	if cfg.RunTimeout == 0 {
		cfg.RunTimeout = 5 * time.Minute
	}
	if cfg.Ctx == nil {
		cfg.Ctx = context.Background()
	}
	if cfg.MaxRuns == 0 {
		cfg.MaxRuns = 3
	}
	if cfg.SubmitsPerMin == 0 {
		cfg.SubmitsPerMin = 5
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Store == nil {
		cfg.Store = NewMemoryStore()
	}
	s := &Server{
		cfg:      cfg,
		limit:    newLimiter(cfg.SubmitsPerMin, time.Minute, cfg.Now),
		slots:    make(chan struct{}, cfg.MaxRuns),
		store:    cfg.Store,
		authFail: newLimiter(10, time.Minute, cfg.Now),
	}
	if cfg.StaffToken != "" {
		s.staffHash, s.staffOn = sha256.Sum256([]byte(cfg.StaffToken)), true
	}
	return s
}

// [표현] Handler 는 경로를 연결한 http.Handler 를 돌려준다.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/candidate/screen", s.submit)
	mux.HandleFunc("GET /v1/candidate/{thread_id}/dossier", s.dossier)
	mux.HandleFunc("GET /v1/jobs", s.listJobs)
	mux.HandleFunc("GET /v1/jobs/{job_id}", s.getJob)
	if s.staffOn {
		mux.HandleFunc("POST /v1/staff/jobs", s.staffOnly(s.createJob))
		mux.HandleFunc("PUT /v1/staff/jobs/{job_id}", s.staffOnly(s.updateJob))
		mux.HandleFunc("POST /v1/staff/submissions", s.staffOnly(s.staffImport))
		mux.HandleFunc("GET /v1/staff/drive/files", s.staffOnly(s.driveFiles))
		mux.HandleFunc("GET /v1/staff/links", s.staffOnly(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]string{"notion_db_url": s.cfg.NotionDBURL})
		}))
		mux.HandleFunc("GET /v1/staff/submissions", s.staffOnly(s.staffList))
		mux.HandleFunc("GET /v1/staff/submissions/{thread_id}", s.staffOnly(s.staffDetail))
	}
	return mux
}

// [응용] Wait 는 진행 중인 심사가 끝나기를 기다린다. ctx 가 끝나면 기다림을 그만둔다.
func (s *Server) Wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// [표현] JSON 응답을 쓴다.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// [표현] {"error": 메시지} 응답을 쓴다.
func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // 운영체제 난수가 안 되는 것은 복구할 수 없다
	}
	return hex.EncodeToString(b)
}

// [표현] checkUpload 는 확장자와 내용이 맞는지 본다. 이름은 믿지 않는다.
func checkUpload(ext string, data []byte) error {
	if len(data) == 0 {
		return errors.New("빈 파일입니다")
	}
	switch ext {
	case ".pdf":
		if !strings.HasPrefix(string(data[:min(5, len(data))]), "%PDF-") {
			return errors.New("PDF 파일이 아닙니다")
		}
	case ".txt":
		if !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
			return errors.New("UTF-8 텍스트가 아닙니다")
		}
	}
	return nil
}

// [표현] clientIP 는 연결 상대의 IP 다. X-Forwarded-For 같은 헤더는 클라이언트가 마음대로 쓸 수 있어 믿지 않는다.
// 프록시 뒤에서는 모든 요청이 프록시 IP 하나로 보인다. 프록시를 두면 믿을 수 있는 프록시가 붙인 헤더만 읽게 바꾼다.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// [응용] dedupeKey 는 (scope, 파일 내용)을 알아보는 키다. scope 는 "job:<공고 ID>" 또는 "role:<직무 이름>" 이다. 16진수 문자열이다.
func dedupeKey(scope string, data []byte) string {
	h := sha256.New()
	h.Write([]byte(scope))
	h.Write([]byte{0}) // scope 와 내용의 경계
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

// [응용] existing 은 같은 접수가 이미 있고 아직 살아 있으면 그 ID 를 돌려준다. 실패한 접수는 다시 낼 수 있게 "없는 것"으로 본다.
// stale 은 실패한 옛 접수의 ID 다(새 접수가 그 자리를 이어받는다).
func (s *Server) existing(ctx context.Context, key string) (live, stale string, err error) {
	cur, err := s.store.Owner(ctx, key)
	if err != nil || cur == "" {
		return "", "", err
	}
	cp, err := s.cfg.Saver.LoadLatest(ctx, cur)
	if err != nil {
		return "", "", err
	}
	if cp != nil && cp.Status == engine.StatusFailed {
		return "", cur, nil
	}
	return cur, "", nil
}

// [표현] 중복 접수에 409 와 기존 접수 ID 를 쓴다.
func (s *Server) duplicate(w http.ResponseWriter, id string) {
	writeJSON(w, http.StatusConflict, map[string]string{
		"error":     "같은 직무로 같은 이력서가 이미 접수되어 있습니다",
		"thread_id": id, // 조회 코드는 다시 알려 주지 않는다
	})
}

// [표현·응용] 공개 접수 입구: 요청 제한, 입력 읽기, 직무 결정, 접수.
func (s *Server) submit(w http.ResponseWriter, r *http.Request) {
	if ok, wait := s.limit.allow(clientIP(r)); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		writeErr(w, http.StatusTooManyRequests, "요청이 너무 많습니다. 잠시 뒤에 다시 시도하세요")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload+(64<<10)) // 파일 + 폼 여분
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeErr(w, http.StatusRequestEntityTooLarge, "파일이 너무 큽니다 (최대 5MB)")
			return
		}
		writeErr(w, http.StatusBadRequest, "multipart 형식이 아닙니다")
		return
	}
	defer r.MultipartForm.RemoveAll()

	role, jd, scope, ok := s.resolveRole(w, r, strings.TrimSpace(r.FormValue("target_role")), strings.TrimSpace(r.FormValue("job_id")))
	if !ok {
		return
	}
	jobID := strings.TrimSpace(r.FormValue("job_id"))
	f, hdr, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "file 항목이 없습니다")
		return
	}
	defer f.Close()
	ext := strings.ToLower(filepath.Ext(hdr.Filename))
	if ext != ".txt" && ext != ".pdf" {
		writeErr(w, http.StatusBadRequest, ".txt 또는 .pdf 파일만 받습니다")
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, maxUpload+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "파일을 읽지 못했습니다")
		return
	}
	if len(data) > maxUpload {
		writeErr(w, http.StatusRequestEntityTooLarge, "파일이 너무 큽니다 (최대 5MB)")
		return
	}
	if err := checkUpload(ext, data); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	// 연봉 검사를 끄는 건 담당자만 한다. 후보자 경로는 누구나 부를 수 있어서, 담당자 토큰이 있을 때만 받는다.
	skip := r.FormValue("skip_salary") == "1" && s.isStaff(r)
	s.accept(w, r, role, jobID, jd, scope, ext, data, skip)
}

// [표현·응용] resolveRole 은 공고(job_id)를 고르면 직무 이름과 공고 본문을 공고에서 가져오고(target_role 은 무시), 안 고르면 예전처럼 target_role 을 쓴다.
// 실패하면 응답을 쓰고 ok=false 를 돌려준다. scope 는 중복을 가르는 기준이다: 공고 접수와 직무 이름만 적은 접수는 서로 다른 것으로 본다.
func (s *Server) resolveRole(w http.ResponseWriter, r *http.Request, role, jobID string) (outRole, jd, scope string, ok bool) {
	if !utf8.ValidString(role) { // 깨진 글자가 직무 이름으로 저장되고 LLM 에 가지 않게
		writeErr(w, http.StatusBadRequest, "target_role 은 UTF-8 이어야 합니다")
		return "", "", "", false
	}
	if jobID != "" {
		job, err := s.store.GetJob(r.Context(), jobID)
		if err != nil {
			log.Printf("공고 조회 실패 %s: %v", jobID, err)
			writeErr(w, http.StatusInternalServerError, "접수하지 못했습니다")
			return "", "", "", false
		}
		if job == nil {
			writeErr(w, http.StatusBadRequest, "공고를 찾을 수 없습니다")
			return "", "", "", false
		}
		role, jd, scope = job.Title, job.Description, "job:"+job.ID
	} else {
		if role == "" || len([]rune(role)) > maxRoleLen {
			writeErr(w, http.StatusBadRequest, "target_role 은 1~100자여야 합니다 (또는 job_id 로 공고를 고르세요)")
			return "", "", "", false
		}
		scope = "role:" + role
	}
	return role, jd, scope, true
}

// [표현·응용] accept 는 확인을 마친 이력서(내용 data, 확장자 ext)를 접수한다: 중복 확인, 심사 자리, 저장, 기록, 심사 시작.
func (s *Server) accept(w http.ResponseWriter, r *http.Request, role, jobID, jd, scope, ext string, data []byte, skipSalary bool) {
	key := dedupeKey(scope, data)
	live, stale, err := s.existing(r.Context(), key)
	if err != nil {
		log.Printf("중복 확인 실패: %v", err)
		writeErr(w, http.StatusInternalServerError, "접수하지 못했습니다")
		return
	}
	if live != "" {
		s.duplicate(w, live)
		return
	}

	select { // 자리가 없으면 기다리게 하지 않고 바로 돌려보낸다
	case s.slots <- struct{}{}:
	default:
		w.Header().Set("Retry-After", "30")
		writeErr(w, http.StatusServiceUnavailable, "지금 심사가 많습니다. 잠시 뒤에 다시 시도하세요")
		return
	}
	id, code := randHex(16), randHex(16)
	ctx := r.Context()
	taken, err := s.store.Reserve(ctx, key, id, stale)
	if err != nil {
		<-s.slots
		log.Printf("중복 표 기록 실패: %v", err)
		writeErr(w, http.StatusInternalServerError, "접수하지 못했습니다")
		return
	}
	if taken != "" { // 같은 파일이 동시에 두 번 들어온 경우
		<-s.slots
		s.duplicate(w, taken)
		return
	}
	name := id + ext // 파일 이름은 서버가 정한다. 올린 이름은 쓰지 않는다
	if err := s.save(name, data); err != nil {
		s.abort(key, id, "")
		log.Printf("업로드 저장 실패: %v", err)
		writeErr(w, http.StatusInternalServerError, "저장하지 못했습니다")
		return
	}
	sum := sha256.Sum256([]byte(code))
	sub := domain.Submission{ID: id, CodeHash: hex.EncodeToString(sum[:]), Role: role, ResumeFile: name, CreatedAt: s.cfg.Now(), JobID: jobID}
	if err := s.store.Add(ctx, sub); err != nil {
		s.abort(key, id, name)
		log.Printf("접수 기록 실패: %v", err)
		writeErr(w, http.StatusInternalServerError, "접수하지 못했습니다")
		return
	}

	s.wg.Add(1)
	go s.run(id, name, role, jd, skipSalary)

	writeJSON(w, http.StatusAccepted, map[string]string{
		"thread_id":   id,
		"access_code": code, // 이번 한 번만 보여 준다
	})
}

// [응용] save 는 UploadDir 안에만 쓴다. (os.Root 가 폴더 밖으로 나가는 것을 막는다)
func (s *Server) save(name string, data []byte) error {
	root, err := os.OpenRoot(s.cfg.UploadDir)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// [응용] 심사 한 건을 그래프로 돌린다. 끝나면 심사 자리를 돌려준다.
func (s *Server) run(id, resume, role, jd string, skipSalary bool) {
	defer s.wg.Done()
	defer func() { <-s.slots }()
	ctx, cancel := context.WithTimeout(s.cfg.Ctx, s.cfg.RunTimeout)
	defer cancel()
	in := screening.CandidateScreeningState{ThreadID: id, ResumePath: resume, TargetRole: role, JobDescription: jd, SkipSalary: skipSalary}
	if _, err := s.cfg.Graph.Invoke(ctx, id, in); err != nil {
		log.Printf("심사 실패 %s: %v", id, err) // 응답에는 원인을 싣지 않는다
	}
}

// [응용] abort 는 접수 도중 실패했을 때 잡아 둔 것을 되돌린다: 중복 키, (저장했다면) 파일, 심사 자리.
func (s *Server) abort(key, id, file string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second) // 요청 ctx 는 이미 취소됐을 수 있다
	defer cancel()
	if err := s.store.Release(ctx, key, id); err != nil {
		log.Printf("중복 키를 놓지 못했다 %s: %v", id, err)
	}
	if file != "" {
		if root, err := os.OpenRoot(s.cfg.UploadDir); err == nil {
			root.Remove(file)
			root.Close()
		}
	}
	<-s.slots
}

// [응용] authorized 는 조회 코드가 맞는지 시간이 일정한 비교로 확인한다. 없는 접수는 항상 틀린 것으로 본다.
func (s *Server) authorized(ctx context.Context, id, code string) (bool, error) {
	sub, err := s.store.Get(ctx, id)
	if err != nil {
		return false, err
	}
	var want [sha256.Size]byte
	known := false
	if sub != nil {
		if b, err := hex.DecodeString(sub.CodeHash); err == nil && len(b) == sha256.Size {
			copy(want[:], b)
			known = true
		}
	}
	got := sha256.Sum256([]byte(code))
	return subtle.ConstantTimeCompare(want[:], got[:]) == 1 && known, nil
}

type dossierView struct {
	Status        string `json:"status"` // pending, running, done, failed
	Stage         string `json:"stage"`  // queued, intake, review, consensus, publish, done, failed
	FinalDecision string `json:"final_decision,omitempty"`
	IsConsensus   *bool  `json:"is_consensus,omitempty"`
}

// [표현] 접수 ID 와 조회 코드로 결과 문서를 돌려준다.
func (s *Server) dossier(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("thread_id")
	ok, err := s.authorized(r.Context(), id, r.Header.Get("X-Access-Code"))
	if err != nil {
		log.Printf("조회 실패 %s: %v", id, err)
		writeErr(w, http.StatusInternalServerError, "조회하지 못했습니다")
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "찾을 수 없습니다") // 없는 ID 와 틀린 코드를 구별해 주지 않는다
		return
	}
	cp, err := s.cfg.Saver.LoadLatest(r.Context(), id)
	if err != nil {
		log.Printf("조회 실패 %s: %v", id, err)
		writeErr(w, http.StatusInternalServerError, "조회하지 못했습니다")
		return
	}
	status, stage := progress(cp)
	v := dossierView{Status: status, Stage: stage}
	code := http.StatusAccepted // 아직 끝나지 않았다
	if status == "done" || status == "failed" {
		code = http.StatusOK
	}
	if status == "done" {
		var st screening.CandidateScreeningState
		if err := json.Unmarshal(cp.State, &st); err != nil {
			log.Printf("상태 해석 실패 %s: %v", id, err)
			writeErr(w, http.StatusInternalServerError, "조회하지 못했습니다")
			return
		}
		v.FinalDecision, v.IsConsensus = st.FinalDecision, &st.IsConsensus
	}
	writeJSON(w, code, v)
}
