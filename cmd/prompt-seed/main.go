// [진입점] prompt-seed 는 내장 프롬프트(prompts/*.txt)를 Langfuse 에 production 라벨로 등록한다.
// 실행: go run ./cmd/prompt-seed   (LANGFUSE_PUBLIC_KEY, LANGFUSE_SECRET_KEY, 선택 LANGFUSE_HOST 가 환경에 있어야 한다)
// 실행할 때마다 각 프롬프트의 새 버전이 하나씩 생긴다. 지우거나 덮어쓰지는 않는다.
package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"hrscreener/internal/envfile"
	"hrscreener/internal/langfuse"
	"hrscreener/prompts"
)

func main() {
	envfile.Must(".env") // 있으면 .env 의 값을 쓴다(터미널에서 정한 값이 우선)
	c, err := langfuse.NewFromEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	for _, name := range []string{"facts", "tech", "hr", "consensus"} {
		text, err := prompts.Get(name)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		v, labels, err := c.CreatePrompt(ctx, name, text, []string{"production"})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("%-10s 버전 %d, 라벨 %s\n", name, v, strings.Join(labels, ","))
	}
}
