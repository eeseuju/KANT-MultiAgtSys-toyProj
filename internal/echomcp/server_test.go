package echomcp

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestEchoOverStreamableHTTP(t *testing.T) {
	ts := httptest.NewServer(NewHandler(NewServer()))
	defer ts.Close()

	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0.1.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ts.URL}, nil)
	if err != nil {
		t.Fatalf("연결 실패: %v", err)
	}
	defer session.Close()

	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("도구 목록 실패: %v", err)
	}
	if len(tools.Tools) != 1 || tools.Tools[0].Name != "echo" {
		t.Fatalf("도구 목록이 예상과 다름: %+v", tools.Tools)
	}

	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "echo",
		Arguments: map[string]any{"text": "안녕"},
	})
	if err != nil {
		t.Fatalf("호출 실패: %v", err)
	}
	if res.IsError {
		t.Fatalf("도구가 오류를 돌려줌: %+v", res.Content)
	}
	out, ok := res.StructuredContent.(map[string]any)
	if !ok || out["text"] != "안녕" {
		t.Fatalf("결과가 예상과 다름: %#v", res.StructuredContent)
	}
}
