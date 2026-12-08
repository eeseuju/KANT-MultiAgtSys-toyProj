// Package prompts 는 LLM 에 주는 지시문을 담는다. U11 에서 Langfuse 프롬프트 레지스트리로 대체된다.
package prompts

import (
	"embed"
	"fmt"
)

//go:embed *.txt
var files embed.FS

// Get 은 이름(예: "facts")의 프롬프트를 돌려준다. 파일은 prompts/<이름>.txt 이다.
func Get(name string) (string, error) {
	b, err := files.ReadFile(name + ".txt")
	if err != nil {
		return "", fmt.Errorf("프롬프트 %q 없음: %w", name, err)
	}
	return string(b), nil
}
