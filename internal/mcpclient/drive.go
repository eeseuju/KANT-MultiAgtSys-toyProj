package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"hrscreener/internal/source"
	"hrscreener/internal/trace"
)

const (
	driveReadFile    = "read_file_content"
	maxDriveTextSize = 1 << 20 // source.Local 의 .txt 상한과 같다
)

// Drive 는 Google Drive MCP 서버에서 파일의 글자를 읽어 오는 어댑터다. api.DriveReader 를 만족한다.
// 호출할 때마다 연결하고 닫는다.
type Drive struct {
	Endpoint string            // 예: https://drivemcp.googleapis.com/mcp/v1
	Auth     auth.OAuthHandler // 로그인 토큰. 시험 서버에서는 nil
	FolderID string            // 있으면 목록(고르기)을 이 폴더와 그 아래 폴더의 파일로 좁힌다
	Timeout  time.Duration     // 0 이면 30초
}

// ReadText 는 Drive 파일 하나의 제목과 글자를 돌려준다. PDF 는 Drive 가 글자로 바꿔 준다.
func (d *Drive) ReadText(ctx context.Context, fileID string) (title, text string, err error) {
	ctx, span := trace.Start(ctx, "tool", driveReadFile)
	defer func() { span.End(err) }()
	raw, err := d.call(ctx, driveReadFile, map[string]any{"fileId": fileID})
	if err != nil {
		return "", "", err
	}
	var out struct {
		Title       string `json:"title"`
		FileContent string `json:"fileContent"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return "", "", fmt.Errorf("Drive MCP 결과 해석 실패: %w", err)
	}
	if out.FileContent == "" {
		return "", "", errors.New("Drive 가 이 파일의 글자를 돌려주지 않았다 (지원하지 않는 형식이거나 이미지뿐인 파일일 수 있다)")
	}
	if len(out.FileContent) > maxDriveTextSize {
		return "", "", fmt.Errorf("파일 글자가 너무 많다 (최대 %d 바이트)", maxDriveTextSize)
	}
	return out.Title, out.FileContent, nil
}

// call 은 연결하고 도구를 한 번 부른 뒤 닫는다. 응답 글을 돌려준다.
func (d *Drive) call(ctx context.Context, tool string, args map[string]any) (string, error) {
	timeout := d.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "hrscreener", Version: "v0.1.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: d.Endpoint, OAuthHandler: d.Auth, HTTPClient: &http.Client{Timeout: timeout},
	}, nil)
	if err != nil {
		return "", fmt.Errorf("Drive MCP 연결 실패: %w", err)
	}
	defer session.Close()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return "", fmt.Errorf("Drive MCP 호출 실패: %w", err)
	}
	raw := textOf(res.Content)
	if res.IsError {
		return "", fmt.Errorf("Drive MCP 도구 오류: %s", raw)
	}
	return raw, nil
}

const (
	driveFolder   = "application/vnd.google-apps.folder"
	driveListSize = 30
)

// List 는 query 가 비면 최근 파일을, 아니면 제목에 query 가 든 파일을 돌려준다. 폴더는 뺀다.
// FolderID 가 있으면 그 폴더 아래(하위 폴더 포함)의 파일만 돌려준다. 이것은 고르기 화면을 좁힐 뿐 읽기 권한의 경계는 아니다(shortcut: 접수 때 파일이 폴더 안에 있는지는 다시 확인하지 않는다).
func (d *Drive) List(ctx context.Context, query string) (files []source.DriveFile, err error) {
	tool, args := "list_recent_files", map[string]any{"pageSize": driveListSize, "excludeContentSnippets": true}
	if query != "" || d.FolderID != "" {
		conds := []string{"trashed = false"}
		if d.FolderID != "" {
			conds = append(conds, "'"+d.FolderID+"' in ancestors") // ID 는 설정 때 영문·숫자·-_ 만 받아 검사했다
		}
		if query != "" {
			esc := strings.NewReplacer("\\", "\\\\", "'", "\\'").Replace(query) // Drive 검색식의 작은따옴표 문자열 안에 넣으므로 \ 와 ' 를 막는다
			conds = append(conds, "title contains '"+esc+"'")
		}
		tool, args = "search_files", map[string]any{"query": strings.Join(conds, " and "), "pageSize": driveListSize, "excludeContentSnippets": true, "orderBy": "modifiedTime desc"}
	}
	ctx, span := trace.Start(ctx, "tool", tool)
	defer func() { span.End(err) }()
	raw, err := d.call(ctx, tool, args)
	if err != nil {
		return nil, err
	}
	var out struct {
		Files []source.DriveFile `json:"files"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("Drive MCP 결과 해석 실패: %w", err)
	}
	for _, f := range out.Files {
		if f.MimeType != driveFolder {
			files = append(files, f)
		}
	}
	return files, nil
}
