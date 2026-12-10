package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"hrscreener/internal/source"
)

type fakeDrive struct {
	text  string
	err   error
	got   string // 마지막으로 받은 파일 ID
	files []source.DriveFile
	query string // 마지막으로 받은 검색어
}

func (f *fakeDrive) List(_ context.Context, q string) ([]source.DriveFile, error) {
	f.query = q
	return f.files, f.err
}

func (f *fakeDrive) ReadText(_ context.Context, id string) (string, string, error) {
	f.got = id
	return "이력서.pdf", f.text, f.err
}

func importReq(h http.Handler, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/v1/staff/submissions", strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestDriveFileID(t *testing.T) {
	const id = "1qYN9X4eomLIklWVFl47d00-0bg03eec_"
	for in, want := range map[string]string{
		id: id,
		"https://drive.google.com/file/d/" + id + "/view?usp=drivesdk":  id,
		"https://docs.google.com/document/d/" + id + "/edit":            id,
		"https://drive.google.com/open?id=" + id:                        id,
		"https://drive.google.com/drive/folders/" + id + "?usp=sharing": id,
		"  " + id + " ": id,
	} {
		if got, ok := DriveFileID(in); !ok || got != want {
			t.Errorf("%q → %q %v", in, got, ok)
		}
	}
	for _, bad := range []string{"", "짧음", "../../etc/passwd", "http://drive.google.com/file/d/" + id, "https://evil.example/file/d/" + id, "https://drive.google.com/", id + "/../x"} {
		if got, ok := DriveFileID(bad); ok {
			t.Errorf("%q 는 거절돼야 한다: %q", bad, got)
		}
	}
}

func TestStaffImport(t *testing.T) {
	fd := &fakeDrive{text: "김하늘 백엔드 5년 Drive 에서 읽음"}
	e := newEnv(t, fakeLlm{}, withStaff, func(c *Config) { c.Drive = fd })
	const body = `{"drive_file":"https://drive.google.com/file/d/1qYN9X4eomLIklWVFl47d00-0bg03eec_/view","target_role":"백엔드 개발자"}`

	if rec := importReq(e.h, "", body); rec.Code != http.StatusUnauthorized {
		t.Fatalf("토큰 없이는 안 된다: %d", rec.Code)
	}
	rec := importReq(e.h, staffToken, body)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("접수: %d %s", rec.Code, rec.Body)
	}
	if fd.got != "1qYN9X4eomLIklWVFl47d00-0bg03eec_" {
		t.Errorf("링크에서 ID 를 꺼내 읽어야 한다: %q", fd.got)
	}
	waitDone(t, e)
	if names, _ := os.ReadDir(e.upload); len(names) != 1 || !strings.HasSuffix(names[0].Name(), ".txt") {
		t.Errorf("읽은 글자가 .txt 로 저장돼야 한다: %v", names)
	}
	// 같은 내용·같은 직무는 중복
	if rec := importReq(e.h, staffToken, body); rec.Code != http.StatusConflict {
		t.Errorf("중복: %d %s", rec.Code, rec.Body)
	}
}

func TestStaffImportErrors(t *testing.T) {
	fd := &fakeDrive{text: "내용"}
	e := newEnv(t, fakeLlm{}, withStaff, func(c *Config) { c.Drive = fd })
	const id = "1qYN9X4eomLIklWVFl47d00-0bg03eec_"
	for name, tc := range map[string]struct {
		body string
		want int
	}{
		"깨진 JSON":  {`{`, http.StatusBadRequest},
		"ID 형식 아님": {`{"drive_file":"../x","target_role":"a"}`, http.StatusBadRequest},
		"직무 없음":    {`{"drive_file":"` + id + `"}`, http.StatusBadRequest},
		"없는 공고":    {`{"drive_file":"` + id + `","job_id":"nope"}`, http.StatusBadRequest},
	} {
		if rec := importReq(e.h, staffToken, tc.body); rec.Code != tc.want {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	fd.err = errors.New("토큰 만료")
	if rec := importReq(e.h, staffToken, `{"drive_file":"`+id+`","target_role":"a"}`); rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "토큰 만료") {
		t.Errorf("Drive 실패는 502 와 원인: %d %s", rec.Code, rec.Body)
	}
	fd.err, fd.text = nil, "\x00바이너리"
	if rec := importReq(e.h, staffToken, `{"drive_file":"`+id+`","target_role":"a"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("NUL 이 든 글자: %d", rec.Code)
	}
	// 실패한 접수가 심사 자리를 붙잡고 있지 않아야 한다
	fd.text = "정상 내용"
	if rec := importReq(e.h, staffToken, `{"drive_file":"`+id+`","target_role":"a"}`); rec.Code != http.StatusAccepted {
		t.Errorf("실패 뒤에도 접수돼야 한다: %d %s", rec.Code, rec.Body)
	}
	waitDone(t, e)

	off := newEnv(t, fakeLlm{}, withStaff) // Drive 가 꺼진 서버
	if rec := importReq(off.h, staffToken, `{"drive_file":"`+id+`","target_role":"a"}`); rec.Code != http.StatusNotImplemented {
		t.Errorf("Drive 꺼짐: %d", rec.Code)
	}
}

func TestDriveFilesList(t *testing.T) {
	fd := &fakeDrive{files: []source.DriveFile{{ID: "1qYN9X4eomLIklWVFl47d00-0bg03eec_", Title: "이력서.pdf", MimeType: "application/pdf"}}}
	e := newEnv(t, fakeLlm{}, withStaff, func(c *Config) { c.Drive = fd })

	if rec := staffGet(e.h, "/v1/staff/drive/files", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("토큰 없이는 안 된다: %d", rec.Code)
	}
	rec := staffGet(e.h, "/v1/staff/drive/files?q=이력서", staffToken, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "이력서.pdf") || fd.query != "이력서" {
		t.Fatalf("목록: %d %s (query=%q)", rec.Code, rec.Body, fd.query)
	}
	if rec := staffGet(e.h, "/v1/staff/drive/files?q="+strings.Repeat("가", 101), staffToken, ""); rec.Code != http.StatusBadRequest {
		t.Errorf("너무 긴 검색어: %d", rec.Code)
	}
	fd.files = nil
	if rec := staffGet(e.h, "/v1/staff/drive/files", staffToken, ""); !strings.Contains(rec.Body.String(), `"files":[]`) {
		t.Errorf("빈 목록은 null 이 아니라 []: %s", rec.Body)
	}
	fd.err = errors.New("토큰 만료")
	if rec := staffGet(e.h, "/v1/staff/drive/files", staffToken, ""); rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "토큰 만료") {
		t.Errorf("Drive 실패: %d %s", rec.Code, rec.Body)
	}
	off := newEnv(t, fakeLlm{}, withStaff)
	if rec := staffGet(off.h, "/v1/staff/drive/files", staffToken, ""); rec.Code != http.StatusNotImplemented {
		t.Errorf("Drive 꺼짐: %d", rec.Code)
	}
}
