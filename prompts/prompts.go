// [도메인] Package prompts 는 LLM 에 주는 지시문을 담는다.
// 기본은 실행 파일에 포함한 파일이고, Langfuse 에서 가져오는 구현은 internal/langfuse 에 있다.
package prompts

import (
	"context"
	"embed"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

//go:embed *.txt
var files embed.FS

// Source 는 이름으로 프롬프트 원문(변수 치환 전)을 돌려주는 곳이다.
type Source interface {
	Get(ctx context.Context, name string) (string, error)
}

// Local 은 prompts/<이름>.txt 에서 읽는 Source 다.
type Local struct{}

var _ Source = Local{}

func (Local) Get(_ context.Context, name string) (string, error) { return Get(name) }

// Get 은 이름(예: "facts")의 프롬프트를 돌려준다. 파일은 prompts/<이름>.txt 이다.
func Get(name string) (string, error) {
	b, err := files.ReadFile(name + ".txt")
	if err != nil {
		return "", fmt.Errorf("프롬프트 %q 없음: %w", name, err)
	}
	return string(b), nil
}

// 변수 표시는 Langfuse 와 같은 {{이름}} 이다. JSON 예시의 { } 한 겹은 건드리지 않는다.
var variable = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_]+)\s*\}\}`)

// Render 는 tmpl 의 {{이름}} 을 vars 의 값으로 바꾼다. 값이 없는 변수가 있으면 에러다.
// 한 번만 바꾸므로 값 안에 {{...}} 가 있어도 다시 풀리지 않는다.
func Render(tmpl string, vars map[string]string) (string, error) {
	var missing []string
	out := variable.ReplaceAllStringFunc(tmpl, func(m string) string {
		name := variable.FindStringSubmatch(m)[1]
		v, ok := vars[name]
		if !ok {
			missing = append(missing, name)
			return m
		}
		return v
	})
	if len(missing) > 0 {
		missing = slices.Compact(slices.Sorted(slices.Values(missing)))
		return "", fmt.Errorf("값이 없는 프롬프트 변수: %s", strings.Join(missing, ", "))
	}
	return out, nil
}
