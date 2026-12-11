package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"hrscreener/internal/domain"
	"hrscreener/internal/engine"
	"hrscreener/internal/screening"
)

// [응용] progress 는 마지막 체크포인트로 심사가 어디까지 왔는지 알려 준다.
// status: pending(아직 기록 없음), running, done, failed. stage: 화면에 보여 줄 단계.
func progress(cp *engine.Checkpoint) (status, stage string) {
	if cp == nil {
		return "pending", "queued"
	}
	switch cp.Status {
	case engine.StatusDone:
		return "done", "done"
	case engine.StatusFailed:
		return "failed", "failed"
	}
	// NextNode 는 "다음에 실행할 노드"다. 병렬 갈래의 기록도 NextNode 가 teams 라서 review 로 보인다.
	switch cp.NextNode {
	case screening.NodeSupervisor:
		return "running", "intake"
	case screening.NodeTeams, screening.NodeRetry:
		return "running", "review"
	case screening.NodeConsensus:
		return "running", "consensus"
	case screening.NodePublish:
		return "running", "publish"
	}
	return "running", "intake"
}

// [표현] staffOnly 는 Authorization: Bearer <토큰> 이 맞을 때만 next 를 부른다.
// 틀린 시도가 IP 하나에서 1분에 10번을 넘으면 맞는 토큰이어도 그 분 동안은 받지 않는다(토큰 맞히기를 늦춘다).
// isStaff 는 요청이 맞는 담당자 토큰을 들고 있는지만 본다(실패를 세지 않는다).
func (s *Server) isStaff(r *http.Request) bool {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	got := sha256.Sum256([]byte(tok))
	return s.staffOn && ok && subtle.ConstantTimeCompare(got[:], s.staffHash[:]) == 1
}

// [표현] 담당자 토큰을 확인하는 감싸기. 실패가 쌓이면 429 를 쓴다.
func (s *Server) staffOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ip := clientIP(r)
		if blocked, wait := s.authFail.exceeded(ip); blocked {
			w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
			writeErr(w, http.StatusTooManyRequests, "인증 시도가 너무 많습니다")
			return
		}
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		got := sha256.Sum256([]byte(tok))
		if !ok || subtle.ConstantTimeCompare(got[:], s.staffHash[:]) != 1 {
			s.authFail.allow(ip) // 실패 횟수를 올린다
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeErr(w, http.StatusUnauthorized, "인증이 필요합니다")
			return
		}
		next(w, r)
	}
}

type staffItem struct {
	ThreadID      string    `json:"thread_id"`
	Role          string    `json:"role"`
	JobID         string    `json:"job_id,omitempty"`
	Status        string    `json:"status"`
	Stage         string    `json:"stage"`
	CreatedAt     time.Time `json:"created_at"`
	ApplicantName string    `json:"applicant_name,omitempty"`
	FinalDecision string    `json:"final_decision,omitempty"`
	IsConsensus   *bool     `json:"is_consensus,omitempty"`
	// BranchesDone 은 병렬 구간(teams) 안에서 이미 끝난 갈래다. 단계(stage)는 묶음 전체가 끝나야 바뀌므로,
	// 먼저 끝난 갈래의 말풍선을 바로 띄우려고 따로 알려 준다.
	BranchesDone []string `json:"branches_done,omitempty"`
	InTeams      bool     `json:"in_teams,omitempty"` // 지금 병렬 구간(teams)을 실행 중이다. 재심의(debate_retry) 중이면 false
}

type staffDetail struct {
	staffItem
	YearsOfExp             int                 `json:"years_of_exp"`
	ReconciliationAttempts int                 `json:"reconciliation_attempts"`
	SalaryCheck            any                 `json:"salary_check,omitempty"`
	ConflictReasons        []string            `json:"conflict_reasons"`
	DebateLog              []screening.Message `json:"debate_log"`
	InterviewQuestions     []string            `json:"interview_questions"`
	FailedAt               string              `json:"failed_at,omitempty"` // 실패한 노드 이름
}

// [응용] load 는 접수 기록과 마지막 체크포인트로 항목을 만든다. 상태가 아직 없으면 state 는 nil.
func (s *Server) load(r *http.Request, sub domain.Submission) (staffItem, *screening.CandidateScreeningState, *engine.Checkpoint, error) {
	cp, err := s.cfg.Saver.LoadLatest(r.Context(), sub.ID)
	if err != nil {
		return staffItem{}, nil, nil, err
	}
	status, stage := progress(cp)
	it := staffItem{ThreadID: sub.ID, Role: sub.Role, JobID: sub.JobID, Status: status, Stage: stage, CreatedAt: sub.CreatedAt}
	var st *screening.CandidateScreeningState
	if cp != nil {
		st = new(screening.CandidateScreeningState)
		if err := json.Unmarshal(cp.State, st); err != nil {
			return staffItem{}, nil, nil, err
		}
		it.InTeams = status == "running" && cp.NextNode == screening.NodeTeams
		if it.InTeams && strings.HasPrefix(cp.Node, screening.NodeTeams+"/") {
			if err := s.mergeBranches(r, sub.ID, st, &it); err != nil {
				return staffItem{}, nil, nil, err
			}
		}
		it.ApplicantName = st.ApplicantName
		if status == "done" {
			it.FinalDecision, it.IsConsensus = st.FinalDecision, &st.IsConsensus
		}
	}
	return it, st, cp, nil
}

// mergeBranches 는 병렬 구간에서 먼저 끝난 갈래의 결과를 보이는 상태에 합친다.
// 마지막 기록이 갈래 기록이면, 거꾸로 이어지는 갈래 기록들이 이번 방문에서 끝난 갈래다. (그 기록의 State 는 구간에 들어갈 때의 상태다)
func (s *Server) mergeBranches(r *http.Request, id string, st *screening.CandidateScreeningState, it *staffItem) error {
	rows, err := s.cfg.Saver.List(r.Context(), id)
	if err != nil {
		return err
	}
	prefix := screening.NodeTeams + "/"
	first := len(rows)
	for first > 0 && strings.HasPrefix(rows[first-1].Node, prefix) {
		first--
	}
	for _, row := range rows[first:] {
		var patch screening.CandidateScreeningState
		if err := json.Unmarshal(row.Patch, &patch); err != nil {
			return err
		}
		*st = screening.Merge(*st, patch)
		it.BranchesDone = append(it.BranchesDone, strings.TrimPrefix(row.Node, prefix))
	}
	return nil
}

// [표현] 담당자용 접수 목록.
func (s *Server) staffList(w http.ResponseWriter, r *http.Request) {
	limit, ok := parseLimit(w, r)
	if !ok {
		return
	}
	subs, err := s.store.List(r.Context(), limit, r.URL.Query().Get("job_id")) // job_id 가 없으면 전체
	if err != nil {
		log.Printf("목록 조회 실패: %v", err)
		writeErr(w, http.StatusInternalServerError, "조회하지 못했습니다")
		return
	}
	items := make([]staffItem, 0, len(subs))
	for _, sub := range subs {
		it, _, _, err := s.load(r, sub)
		if err != nil {
			log.Printf("목록 항목 실패 %s: %v", sub.ID, err)
			writeErr(w, http.StatusInternalServerError, "조회하지 못했습니다")
			return
		}
		items = append(items, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"submissions": items})
}

// [표현] 담당자용 접수 상세(진행 단계, 판단 내용).
func (s *Server) staffDetail(w http.ResponseWriter, r *http.Request) {
	sub, err := s.store.Get(r.Context(), r.PathValue("thread_id"))
	if err != nil {
		log.Printf("상세 조회 실패: %v", err)
		writeErr(w, http.StatusInternalServerError, "조회하지 못했습니다")
		return
	}
	if sub == nil {
		writeErr(w, http.StatusNotFound, "찾을 수 없습니다")
		return
	}
	it, st, cp, err := s.load(r, *sub)
	if err != nil {
		log.Printf("상세 조회 실패 %s: %v", sub.ID, err)
		writeErr(w, http.StatusInternalServerError, "조회하지 못했습니다")
		return
	}
	d := staffDetail{staffItem: it, ConflictReasons: []string{}, DebateLog: []screening.Message{}, InterviewQuestions: []string{}}
	if st != nil {
		d.YearsOfExp, d.ReconciliationAttempts = st.YearsOfExp, st.ReconciliationAttempts
		d.SalaryCheck = st.ResumeFacts["salary_check"]
		if st.ConflictReasons != nil {
			d.ConflictReasons = st.ConflictReasons
		}
		if st.DebateLog != nil {
			d.DebateLog = st.DebateLog
		}
		if st.InterviewQuestions != nil {
			d.InterviewQuestions = st.InterviewQuestions
		}
	}
	if it.Status == "failed" {
		d.FailedAt = cp.NextNode // 실패 기록의 NextNode 는 다시 시도할 노드(= 실패한 노드)
	}
	writeJSON(w, http.StatusOK, d)
}

// [표현] parseLimit 는 ?limit= 을 읽는다. 없으면 50. 1~200 이 아니면 400 을 쓰고 false.
func parseLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	v := r.URL.Query().Get("limit")
	if v == "" {
		return 50, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 200 {
		writeErr(w, http.StatusBadRequest, "limit 은 1~200 입니다")
		return 0, false
	}
	return n, true
}
