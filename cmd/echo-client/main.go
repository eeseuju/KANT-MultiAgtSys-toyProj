// [진입점] echo-client: echo-mcp 서버에 붙어 도구 목록을 보고 echo 를 한 번 호출한다.
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	endpoint := "http://127.0.0.1:8080/mcp"
	text := "안녕, MCP"
	if len(os.Args) > 1 {
		text = os.Args[1]
	}

	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "echo-client", Version: "v0.1.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint}, nil)
	if err != nil {
		log.Fatalf("연결 실패: %v", err)
	}
	defer session.Close()

	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		log.Fatalf("도구 목록 실패: %v", err)
	}
	for _, t := range tools.Tools {
		fmt.Printf("도구: %s - %s\n", t.Name, t.Description)
	}

	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "echo",
		Arguments: map[string]any{"text": text},
	})
	if err != nil {
		log.Fatalf("호출 실패: %v", err)
	}
	if res.IsError {
		log.Fatalf("도구 오류: %+v", res.Content)
	}
	fmt.Printf("결과: %v\n", res.StructuredContent)
}
