package mcpclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 가짜 Drive MCP 서버: 도구 이름별로 정해진 글을 돌려주고 마지막 인자를 기억한다.
func fakeDrive(t *testing.T, replies map[string]string) (*Drive, map[string]map[string]any) {
	t.Helper()
	args := map[string]map[string]any{}
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake-drive", Version: "v0"}, nil)
	for name, reply := range replies {
		srv.AddTool(&mcp.Tool{Name: name, InputSchema: map[string]any{"type": "object"}},
			func(_ context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				m := map[string]any{}
				_ = json.Unmarshal(r.Params.Arguments, &m)
				args[r.Params.Name] = m
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: reply}}}, nil
			})
	}
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	t.Cleanup(ts.Close)
	return &Drive{Endpoint: ts.URL}, args
}

const filesReply = `{"files":[{"id":"a","title":"이력서.pdf","mimeType":"application/pdf","modifiedTime":"2026-12-10T05:38:17Z"},{"id":"f","title":"폴더","mimeType":"application/vnd.google-apps.folder"}]}`

func TestDriveListRecentSkipsFolders(t *testing.T) {
	d, args := fakeDrive(t, map[string]string{"list_recent_files": filesReply})
	files, err := d.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].ID != "a" || files[0].Title != "이력서.pdf" {
		t.Errorf("폴더는 빼야 한다: %+v", files)
	}
	if args["list_recent_files"]["excludeContentSnippets"] != true {
		t.Errorf("본문 조각은 받지 않는다: %v", args)
	}
}

func TestDriveListSearchEscapesQuery(t *testing.T) {
	d, args := fakeDrive(t, map[string]string{"search_files": filesReply})
	if _, err := d.List(context.Background(), `김' or title contains '`); err != nil {
		t.Fatal(err)
	}
	q, _ := args["search_files"]["query"].(string)
	// 따옴표가 이스케이프돼서 검색식을 빠져나갈 수 없어야 한다
	if want := `trashed = false and title contains '김\' or title contains \''`; q != want {
		t.Errorf("query = %q, want %q", q, want)
	}
	if _, err := d.List(context.Background(), `a\`); err != nil {
		t.Fatal(err)
	}
	if q, _ := args["search_files"]["query"].(string); !strings.Contains(q, `'a\\'`) {
		t.Errorf("역슬래시도 이스케이프: %q", q)
	}
}

func TestDriveReadText(t *testing.T) {
	d, _ := fakeDrive(t, map[string]string{"read_file_content": `{"title":"이력서.pdf","fileContent":"김하늘 5년"}`})
	title, text, err := d.ReadText(context.Background(), "a")
	if err != nil || title != "이력서.pdf" || text != "김하늘 5년" {
		t.Fatalf("%q %q %v", title, text, err)
	}
	d, _ = fakeDrive(t, map[string]string{"read_file_content": `{"title":"x","fileContent":""}`})
	if _, _, err := d.ReadText(context.Background(), "a"); err == nil {
		t.Error("글자가 비면 에러여야 한다")
	}
}

func TestDriveListFolderScope(t *testing.T) {
	d, args := fakeDrive(t, map[string]string{"search_files": filesReply, "list_recent_files": filesReply})
	d.FolderID = "1AbCdEfGhIjKlMnOp"
	if _, err := d.List(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if q, _ := args["search_files"]["query"].(string); q != "trashed = false and '1AbCdEfGhIjKlMnOp' in ancestors" {
		t.Errorf("폴더만: %q", q)
	}
	if _, ok := args["list_recent_files"]; ok {
		t.Error("폴더가 있으면 최근 파일 도구가 아니라 검색으로 가야 한다(폴더 밖 파일이 섞인다)")
	}
	if _, err := d.List(context.Background(), "이력서"); err != nil {
		t.Fatal(err)
	}
	if q, _ := args["search_files"]["query"].(string); q != "trashed = false and '1AbCdEfGhIjKlMnOp' in ancestors and title contains '이력서'" {
		t.Errorf("폴더 + 제목: %q", q)
	}
}
