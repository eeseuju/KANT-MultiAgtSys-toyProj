// drive-login 은 Google Drive MCP 에 브라우저로 한 번 로그인해 토큰을 저장하고, 도구 목록과 최근 파일 몇 개를 출력해 연결을 확인한다.
// 사전 준비: Google Cloud 콘솔에서 데스크톱 클라이언트를 만들어 .env 에 GOOGLE_CLIENT_ID, GOOGLE_CLIENT_SECRET (U14 가이드 2부).
// 사용: go run ./cmd/drive-login   (토큰이 있으면 로그인 없이 확인만)   go run ./cmd/drive-login -relogin
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"hrscreener/internal/envfile"
	"hrscreener/internal/googleauth"
)

func main() {
	envfile.Must(".env")
	path := flag.String("tokens", googleauth.DefaultPath, "토큰 파일")
	relogin := flag.Bool("relogin", false, "저장된 토큰을 무시하고 다시 로그인")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	if *relogin {
		_ = os.Remove(*path)
	}
	h, err := googleauth.Handler(*path)
	if errors.Is(err, googleauth.ErrNotLoggedIn) {
		if err = googleauth.Login(ctx, *path); err != nil {
			fail("로그인 실패", err)
		}
		fmt.Println("토큰 저장:", *path)
		h, err = googleauth.Handler(*path)
	}
	if err != nil {
		fail("토큰 읽기 실패", err)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "hrscreener", Version: "v0.1.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: googleauth.Endpoint, OAuthHandler: h}, nil)
	if err != nil {
		fail("MCP 연결 실패", err)
	}
	defer session.Close()

	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			fail("도구 목록 실패", err)
		}
		fmt.Println("-", tool.Name)
	}
	// 읽기 전용 확인: PDF 만 최근 수정순으로 5개. 파일 내용은 읽지 않는다.
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "search_files", Arguments: map[string]any{
		"query": "mimeType = 'application/pdf'", "pageSize": 5, "excludeContentSnippets": true, "orderBy": "modifiedTime desc",
	}})
	if err != nil {
		fail("search_files 실패", err)
	}
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			fmt.Println(t.Text)
		}
	}
}

func fail(what string, err error) {
	fmt.Fprintf(os.Stderr, "%s: %v\n", what, err)
	os.Exit(1)
}
