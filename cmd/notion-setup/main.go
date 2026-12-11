// [진입점] notion-setup 은 로그인한 Notion 워크스페이스에 지원자 목록 데이터베이스를 한 번 만든다.
// 사용: go run ./cmd/notion-setup            (워크스페이스 최상위에 비공개로 만든다)
//
//	go run ./cmd/notion-setup -parent <페이지 ID>  (그 페이지 아래에 만든다)
//
// 실행할 때마다 새 데이터베이스가 생기므로 한 번만 실행한다. 결과(응답 원문)를 그대로 출력한다.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"hrscreener/internal/envfile"
	"hrscreener/internal/notionauth"
	"hrscreener/internal/publish"
)

func main() {
	envfile.Must(".env")
	path := flag.String("tokens", notionauth.DefaultPath, "토큰 파일")
	parent := flag.String("parent", "", "부모 페이지 ID. 비우면 워크스페이스 최상위(비공개)")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	h, err := notionauth.Handler(*path)
	if err != nil {
		fail("토큰 읽기 실패", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "hrscreener", Version: "v0.1.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: notionauth.Endpoint, OAuthHandler: h}, nil)
	if err != nil {
		fail("MCP 연결 실패", err)
	}
	defer session.Close()

	args := map[string]any{"title": publish.NotionDBTitle, "schema": publish.NotionDBSchema}
	if *parent != "" {
		args["parent"] = map[string]any{"type": "page_id", "page_id": *parent}
	}
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "notion-create-database", Arguments: args})
	if err != nil {
		fail("데이터베이스 만들기 실패", err)
	}
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			fmt.Println(t.Text)
		}
	}
	if res.IsError {
		os.Exit(1)
	}
}

func fail(what string, err error) {
	fmt.Fprintf(os.Stderr, "%s: %v\n", what, err)
	os.Exit(1)
}
