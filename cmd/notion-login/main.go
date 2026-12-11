// [진입점] notion-login 은 Notion MCP 에 브라우저로 한 번 로그인해 토큰을 저장하고, 도구 목록을 출력해 연결을 확인한다.
// 사용: go run ./cmd/notion-login        (토큰이 있으면 로그인 없이 도구 목록만 본다)
//
//	go run ./cmd/notion-login -relogin  (처음부터 다시 로그인)
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"hrscreener/internal/envfile"
	"hrscreener/internal/notionauth"
)

func main() {
	envfile.Must(".env")
	path := flag.String("tokens", notionauth.DefaultPath, "토큰 파일")
	relogin := flag.Bool("relogin", false, "저장된 토큰을 무시하고 다시 로그인")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	if *relogin {
		_ = os.Remove(*path)
	}
	h, err := notionauth.Handler(*path)
	if errors.Is(err, notionauth.ErrNotLoggedIn) {
		if err = notionauth.Login(ctx, *path); err != nil {
			fail("로그인 실패", err)
		}
		fmt.Println("토큰 저장:", *path)
		h, err = notionauth.Handler(*path)
	}
	if err != nil {
		fail("토큰 읽기 실패", err)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "hrscreener", Version: "v0.1.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: notionauth.Endpoint, OAuthHandler: h}, nil)
	if err != nil {
		fail("MCP 연결 실패", err)
	}
	defer session.Close()

	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			fail("도구 목록 실패", err)
		}
		schema, _ := json.Marshal(tool.InputSchema)
		fmt.Printf("- %s\n  %s\n", tool.Name, schema)
	}
}

func fail(what string, err error) {
	fmt.Fprintf(os.Stderr, "%s: %v\n", what, err)
	os.Exit(1)
}
