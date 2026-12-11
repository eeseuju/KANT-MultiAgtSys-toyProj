package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"hrscreener/internal/domain"
)

const (
	maxTitleLen = 100  // 공고 제목(직무 이름) 글자 수 상한
	maxJDLen    = 8000 // 공고 본문 글자 수 상한. 심사마다 LLM 에 여러 번 들어가므로 비용에 직접 닿는다
)

type jobView struct {
	ID          string    `json:"job_id"`
	Title       string    `json:"title"`
	Description string    `json:"description,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// [표현] readJobInput 은 공고 등록과 수정이 같이 쓰는 본문 읽기와 검사다. 틀리면 응답을 쓰고 ok=false.
func readJobInput(w http.ResponseWriter, r *http.Request) (title, desc string, ok bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeErr(w, http.StatusRequestEntityTooLarge, "요청이 너무 큽니다")
		} else {
			writeErr(w, http.StatusBadRequest, "요청을 읽지 못했습니다")
		}
		return "", "", false
	}
	// encoding/json 은 깨진 UTF-8 을 에러 없이 U+FFFD(�)로 바꿔 버린다. 한글이 깨진 채 저장되지 않게 먼저 거른다.
	if !utf8.Valid(raw) {
		writeErr(w, http.StatusBadRequest, "요청은 UTF-8 이어야 합니다")
		return "", "", false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields() // 철자가 틀린 필드를 조용히 무시하지 않는다
	var in struct {
		Title       string `json:"title"`
		Description string `json:"description"`
	}
	if err := dec.Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "title, description 을 담은 JSON 이 필요합니다")
		return "", "", false
	}
	title, desc = strings.TrimSpace(in.Title), strings.TrimSpace(in.Description)
	if n := len([]rune(title)); n < 1 || n > maxTitleLen {
		writeErr(w, http.StatusBadRequest, "title 은 1~100자여야 합니다")
		return "", "", false
	}
	if n := len([]rune(desc)); n < 1 || n > maxJDLen {
		writeErr(w, http.StatusBadRequest, "description 은 1~8000자여야 합니다")
		return "", "", false
	}
	return title, desc, true
}

// [표현] createJob 은 담당자가 공고를 등록한다.
func (s *Server) createJob(w http.ResponseWriter, r *http.Request) {
	title, desc, ok := readJobInput(w, r)
	if !ok {
		return
	}
	j := domain.Job{ID: randHex(8), Title: title, Description: desc, CreatedAt: s.cfg.Now()}
	if err := s.store.CreateJob(r.Context(), j); err != nil {
		log.Printf("공고 저장 실패: %v", err)
		writeErr(w, http.StatusInternalServerError, "저장하지 못했습니다")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"job_id": j.ID})
}

// [표현] updateJob 은 공고의 제목과 본문을 바꾼다. 이미 낸 접수는 그때의 본문을 복사해 뒀으므로 영향이 없다.
func (s *Server) updateJob(w http.ResponseWriter, r *http.Request) {
	title, desc, ok := readJobInput(w, r)
	if !ok {
		return
	}
	found, err := s.store.UpdateJob(r.Context(), r.PathValue("job_id"), title, desc)
	if err != nil {
		log.Printf("공고 수정 실패: %v", err)
		writeErr(w, http.StatusInternalServerError, "저장하지 못했습니다")
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, "찾을 수 없습니다")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// [표현] listJobs 는 누구나 본다. 공고는 원래 공개하는 글이다. 목록에는 본문을 싣지 않는다.
func (s *Server) listJobs(w http.ResponseWriter, r *http.Request) {
	limit, ok := parseLimit(w, r)
	if !ok {
		return
	}
	jobs, err := s.store.ListJobs(r.Context(), limit)
	if err != nil {
		log.Printf("공고 목록 실패: %v", err)
		writeErr(w, http.StatusInternalServerError, "조회하지 못했습니다")
		return
	}
	out := make([]jobView, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, jobView{ID: j.ID, Title: j.Title, CreatedAt: j.CreatedAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": out})
}

// [표현] 공고 한 건을 돌려준다.
func (s *Server) getJob(w http.ResponseWriter, r *http.Request) {
	j, err := s.store.GetJob(r.Context(), r.PathValue("job_id"))
	if err != nil {
		log.Printf("공고 조회 실패: %v", err)
		writeErr(w, http.StatusInternalServerError, "조회하지 못했습니다")
		return
	}
	if j == nil {
		writeErr(w, http.StatusNotFound, "찾을 수 없습니다")
		return
	}
	writeJSON(w, http.StatusOK, jobView{ID: j.ID, Title: j.Title, Description: j.Description, CreatedAt: j.CreatedAt})
}
