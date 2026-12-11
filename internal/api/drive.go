package api

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"hrscreener/internal/source"
)

// DriveReader 는 Google Drive 파일의 글자를 읽어 온다. (mcpclient.Drive 가 구현한다)
type DriveReader interface {
	ReadText(ctx context.Context, fileID string) (title, text string, err error)
	// List 는 query 가 비면 최근 파일, 아니면 제목에 query 가 든 파일을 돌려준다.
	List(ctx context.Context, query string) ([]source.DriveFile, error)
}

var (
	driveID   = regexp.MustCompile(`^[A-Za-z0-9_-]{10,100}$`)
	drivePath = regexp.MustCompile(`/(?:d|folders)/([A-Za-z0-9_-]{10,100})`)
)

// [응용] DriveFileID 는 파일(또는 폴더) ID 그대로, 또는 Drive/Docs 링크(.../d/<ID>/..., .../folders/<ID>, ?id=<ID>)에서 ID 를 꺼낸다.
func DriveFileID(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if driveID.MatchString(s) {
		return s, true
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || (u.Host != "drive.google.com" && u.Host != "docs.google.com") {
		return "", false
	}
	if m := drivePath.FindStringSubmatch(u.Path); m != nil {
		return m[1], true
	}
	if id := u.Query().Get("id"); driveID.MatchString(id) {
		return id, true
	}
	return "", false
}

// [표현·응용] staffImport 는 Drive 파일을 읽어 이력서로 접수한다(담당자 전용). 읽은 글자를 .txt 로 저장하고 업로드와 같은 길로 간다.
// Drive 파일 ID 를 아무나 보낼 수 있으면 담당자의 Drive 를 읽게 되므로 공개 접수에는 두지 않는다.
func (s *Server) staffImport(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Drive == nil {
		writeErr(w, http.StatusNotImplemented, "Drive 연동이 꺼져 있습니다 (서버에 Drive 로그인 설정이 없습니다)")
		return
	}
	var in struct {
		DriveFile  string `json:"drive_file"`
		JobID      string `json:"job_id"`
		TargetRole string `json:"target_role"`
		SkipSalary bool   `json:"skip_salary"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "JSON 형식이 아닙니다")
		return
	}
	fileID, ok := DriveFileID(in.DriveFile)
	if !ok {
		writeErr(w, http.StatusBadRequest, "drive_file 은 Drive 파일 ID 또는 공유 링크여야 합니다")
		return
	}
	role, jd, scope, ok := s.resolveRole(w, r, strings.TrimSpace(in.TargetRole), strings.TrimSpace(in.JobID))
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	_, text, err := s.cfg.Drive.ReadText(ctx, fileID)
	if err != nil {
		log.Printf("Drive 읽기 실패 %s: %v", fileID, err)
		writeErr(w, http.StatusBadGateway, "Drive 에서 읽지 못했습니다: "+err.Error()) // 담당자만 보므로 원인을 알려 준다
		return
	}
	data := []byte(text)
	if err := checkUpload(".txt", data); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.accept(w, r, role, strings.TrimSpace(in.JobID), jd, scope, ".txt", data, in.SkipSalary)
}

// [표현] driveFiles 는 담당자가 화면에서 고를 Drive 파일 목록이다(최근 파일, 또는 ?q= 로 제목 검색).
func (s *Server) driveFiles(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Drive == nil {
		writeErr(w, http.StatusNotImplemented, "Drive 연동이 꺼져 있습니다 (서버에 Drive 로그인 설정이 없습니다)")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len([]rune(q)) > 100 || !utf8.ValidString(q) {
		writeErr(w, http.StatusBadRequest, "검색어는 100자 이하의 UTF-8 이어야 합니다")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	files, err := s.cfg.Drive.List(ctx, q)
	if err != nil {
		log.Printf("Drive 목록 실패: %v", err)
		writeErr(w, http.StatusBadGateway, "Drive 목록을 가져오지 못했습니다: "+err.Error())
		return
	}
	if files == nil {
		files = []source.DriveFile{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": files})
}
