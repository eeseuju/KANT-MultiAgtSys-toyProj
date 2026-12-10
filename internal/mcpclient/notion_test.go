package mcpclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"hrscreener/internal/publish"
)

// 가짜 Notion MCP 서버: 받은 인자를 기억하고 주소가 든 글을 돌려준다.
func fakeNotion(t *testing.T, reply string, isErr bool) (*Notion, *map[string]any) {
	t.Helper()
	var got map[string]any
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake-notion", Version: "v0"}, nil)
	srv.AddTool(&mcp.Tool{Name: notionCreatePages, InputSchema: map[string]any{"type": "object"}},
		func(_ context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			got = map[string]any{}
			_ = json.Unmarshal(r.Params.Arguments, &got)
			return &mcp.CallToolResult{IsError: isErr, Content: []mcp.Content{&mcp.TextContent{Text: reply}}}, nil
		})
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	t.Cleanup(ts.Close)
	return &Notion{Endpoint: ts.URL, DataSourceID: "ds-1"}, &got
}

func TestNotionPublish(t *testing.T) {
	n, got := fakeNotion(t, `{"pages":[{"url":"https://www.notion.so/abc123"}]}`, false)
	loc, err := n.Publish(context.Background(), publish.Dossier{
		ID: "id1", Applicant: "김하늘", Role: "백엔드", Decision: "합격", Years: 5, Consensus: true, Markdown: "# 결과",
	})
	if err != nil {
		t.Fatal(err)
	}
	if loc != "https://www.notion.so/abc123" {
		t.Errorf("주소 = %q", loc)
	}
	parent := (*got)["parent"].(map[string]any)
	if parent["type"] != "data_source_id" || parent["data_source_id"] != "ds-1" {
		t.Errorf("parent = %v", parent)
	}
	page := (*got)["pages"].([]any)[0].(map[string]any)
	props := page["properties"].(map[string]any)
	if props["이름"] != "김하늘" || props["판정"] != "합격" || props["합의"] != "__YES__" || props["접수 ID"] != "id1" {
		t.Errorf("properties = %v", props)
	}
	if _, has := props["연봉 검증"]; has {
		t.Error("빈 값은 보내지 않아야 한다")
	}
	if page["content"] != "# 결과" || (*got)["allow_async"] != false {
		t.Errorf("content/allow_async = %v / %v", page["content"], (*got)["allow_async"])
	}
}

func TestNotionPublishErrors(t *testing.T) {
	n, _ := fakeNotion(t, "권한이 없다", true)
	if _, err := n.Publish(context.Background(), publish.Dossier{Applicant: "a"}); err == nil || !strings.Contains(err.Error(), "권한이 없다") {
		t.Errorf("도구 오류가 전달돼야 한다: %v", err)
	}
	n, _ = fakeNotion(t, "만들었지만 주소 없음", false)
	if _, err := n.Publish(context.Background(), publish.Dossier{Applicant: "a"}); err == nil {
		t.Error("주소가 없으면 에러여야 한다")
	}
}
