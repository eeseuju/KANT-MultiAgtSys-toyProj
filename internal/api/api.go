// Package api 는 지원자가 이력서를 제출하고 결과를 조회하는 HTTP 입구다.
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
	Graph      Graph
	Saver      engine.Checkpointer // 그래프를 컴파일할 때 쓴 것과 같은 저장소
	UploadDir  string              // 올라온 이력서를 두는 폴더. source.Local 의 Root 와 같아야 한다
	Ctx        context.Context     // 심사 실행의 바탕 ctx (추적기가 붙어 있다). 요청 ctx 를 쓰면 응답과 함께 심사가 취소된다
	RunTimeout time.Duration       // 심사 한 건의 제한 시간. 0 이면 5분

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

	mu    sync.Mutex
	codes map[string][sha256.Size]byte // 접수 ID → 조회 코드의 해시. 코드 원문은 저장하지 않는다
	seen  map[[sha256.Size]byte]string // (직무, 파일 내용)의 해시 -> 접수 ID. 중복 제출을 막는다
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
	return &Server{
		cfg:   cfg,
		limit: newLimiter(cfg.SubmitsPerMin, time.Minute, cfg.Now),
		slots: make(chan struct{}, cfg.MaxRuns),
		codes: map[string][sha256.Size]byte{},
		seen:  map[[sha256.Size]byte]string{},
	}
}

// Handler 는 경로를 연결한 http.Handler 를 돌려준다.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/candidate/screen", s.submit)
	mux.HandleFunc("GET /v1/candidate/{thread_id}/dossier", s.dossier)
	return mux
}

// Wait 는 진행 중인 심사가 끝나기를 기다린다. ctx 가 끝나면 기다림을 그만둔다.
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

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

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

// checkUpload 는 확장자와 내용이 맞는지 본다. 이름은 믿지 않는다.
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

// clientIP 는 연결 상대의 IP 다. X-Forwarded-For 같은 헤더는 클라이언트가 마음대로 쓸 수 있어 믿지 않는다.
// 프록시 뒤에서는 모든 요청이 프록시 IP 하나로 보인다. 프록시를 두면 믿을 수 있는 프록시가 붙인 헤더만 읽게 바꾼다.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func dedupeKey(role string, data []byte) [sha256.Size]byte {
	h := sha256.New()
	h.Write([]byte(role))
	h.Write([]byte{0}) // 직무와 내용의 경계
	h.Write(data)
	var k [sha256.Size]byte
	h.Sum(k[:0])
	return k
}

// existing 은 같은 접수가 이미 있고 아직 살아 있으면 그 ID 를 돌려준다. 실패한 접수는 다시 낼 수 있게 "없는 것"으로 본다.
// stale 은 실패한 옛 접수의 ID 다(새 접수가 그 자리를 이어받는다).
func (s *Server) existing(ctx context.Context, key [sha256.Size]byte) (live, stale string, err error) {
	s.mu.Lock()
	cur := s.seen[key]
	s.mu.Unlock()
	if cur == "" {
		return "", "", nil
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

// reserve 는 key 를 id 로 잡는다. 그 사이 다른 요청이 먼저 잡았다면(stale 이 아닌 값이 있으면) 그 ID 를 돌려준다.
func (s *Server) reserve(key [sha256.Size]byte, id, stale string) (taken string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, ok := s.seen[key]; ok && cur != stale {
		return cur
	}
	s.seen[key] = id
	return ""
}

func (s *Server) duplicate(w http.ResponseWriter, id string) {
	writeJSON(w, http.StatusConflict, map[string]string{
		"error":     "같은 직무로 같은 이력서가 이미 접수되어 있습니다",
		"thread_id": id, // 조회 코드는 다시 알려 주지 않는다
	})
}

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

	role := strings.TrimSpace(r.FormValue("target_role"))
	if role == "" || len([]rune(role)) > maxRoleLen {
		writeErr(w, http.StatusBadRequest, "target_role 은 1~100자여야 합니다")
		return
	}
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

	key := dedupeKey(role, data)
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
	if taken := s.reserve(key, id, stale); taken != "" { // 같은 파일이 동시에 두 번 들어온 경우
		<-s.slots
		s.duplicate(w, taken)
		return
	}
	name := id + ext // 파일 이름은 서버가 정한다. 올린 이름은 쓰지 않는다
	if err := s.save(name, data); err != nil {
		s.mu.Lock()
		delete(s.seen, key)
		s.mu.Unlock()
		<-s.slots
		log.Printf("업로드 저장 실패: %v", err)
		writeErr(w, http.StatusInternalServerError, "저장하지 못했습니다")
		return
	}
	s.mu.Lock()
	s.codes[id] = sha256.Sum256([]byte(code))
	s.mu.Unlock()

	s.wg.Add(1)
	go s.run(id, name, role)

	writeJSON(w, http.StatusAccepted, map[string]string{
		"thread_id":   id,
		"access_code": code, // 이번 한 번만 보여 준다
	})
}

// save 는 UploadDir 안에만 쓴다. (os.Root 가 폴더 밖으로 나가는 것을 막는다)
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

func (s *Server) run(id, resume, role string) {
	defer s.wg.Done()
	defer func() { <-s.slots }()
	ctx, cancel := context.WithTimeout(s.cfg.Ctx, s.cfg.RunTimeout)
	defer cancel()
	in := screening.CandidateScreeningState{ThreadID: id, ResumePath: resume, TargetRole: role}
	if _, err := s.cfg.Graph.Invoke(ctx, id, in); err != nil {
		log.Printf("심사 실패 %s: %v", id, err) // 응답에는 원인을 싣지 않는다
	}
}

// authorized 는 조회 코드가 맞는지 시간이 일정한 비교로 확인한다.
func (s *Server) authorized(id, code string) bool {
	s.mu.Lock()
	want, ok := s.codes[id]
	s.mu.Unlock()
	got := sha256.Sum256([]byte(code))
	return subtle.ConstantTimeCompare(want[:], got[:]) == 1 && ok
}

type dossierView struct {
	Status        string `json:"status"` // pending, running, done, failed
	FinalDecision string `json:"final_decision,omitempty"`
	IsConsensus   *bool  `json:"is_consensus,omitempty"`
}

func (s *Server) dossier(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("thread_id")
	if !s.authorized(id, r.Header.Get("X-Access-Code")) {
		writeErr(w, http.StatusNotFound, "찾을 수 없습니다") // 없는 ID 와 틀린 코드를 구별해 주지 않는다
		return
	}
	cp, err := s.cfg.Saver.LoadLatest(r.Context(), id)
	if err != nil {
		log.Printf("조회 실패 %s: %v", id, err)
		writeErr(w, http.StatusInternalServerError, "조회하지 못했습니다")
		return
	}
	if cp == nil {
		writeJSON(w, http.StatusAccepted, dossierView{Status: "pending"})
		return
	}
	switch cp.Status {
	case engine.StatusDone:
		var st screening.CandidateScreeningState
		if err := json.Unmarshal(cp.State, &st); err != nil {
			log.Printf("상태 해석 실패 %s: %v", id, err)
			writeErr(w, http.StatusInternalServerError, "조회하지 못했습니다")
			return
		}
		writeJSON(w, http.StatusOK, dossierView{Status: "done", FinalDecision: st.FinalDecision, IsConsensus: &st.IsConsensus})
	case engine.StatusFailed:
		writeJSON(w, http.StatusOK, dossierView{Status: "failed"})
	default:
		writeJSON(w, http.StatusAccepted, dossierView{Status: string(cp.Status)})
	}
}
