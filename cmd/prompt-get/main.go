// [진입점] prompt-get 은 Langfuse 에서 프롬프트 하나를 가져와 출력한다. 연동이 되는지 확인하는 용도다.
// 실행: go run ./cmd/prompt-get tech
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"hrscreener/internal/envfile"
	"hrscreener/internal/langfuse"
)

func main() {
	envfile.Must(".env") // 있으면 .env 의 값을 쓴다(터미널에서 정한 값이 우선)
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "사용법: go run ./cmd/prompt-get<이름>")
		os.Exit(2)
	}
	c, err := langfuse.NewFromEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	text, err := c.Prompt(ctx, os.Args[1], "")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(text)
}
