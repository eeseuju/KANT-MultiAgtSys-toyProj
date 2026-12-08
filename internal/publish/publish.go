// Package publish 는 심사 결과를 내보내는 곳이다. 지금은 파일, U14 에서 Notion 이 추가된다.
package publish

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// Dossier 는 발행할 결과 문서다.
type Dossier struct {
	Applicant string
	Markdown  string
}

// Publisher 는 문서를 내보내고 그 위치(파일 경로 또는 URL)를 돌려준다.
type Publisher interface {
	Publish(ctx context.Context, d Dossier) (string, error)
}

// File 은 Dir 폴더에 마크다운 파일로 저장한다.
type File struct {
	Dir string
}

var _ Publisher = File{}

func (f File) Publish(ctx context.Context, d Dossier) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := os.MkdirAll(f.Dir, 0o755); err != nil {
		return "", fmt.Errorf("발행 폴더 만들기 실패: %w", err)
	}
	path := filepath.Join(f.Dir, safeName(d.Applicant)+".md")
	if err := os.WriteFile(path, []byte(d.Markdown), 0o644); err != nil {
		return "", fmt.Errorf("발행 파일 쓰기 실패: %w", err)
	}
	return path, nil
}

// safeName 은 파일 이름에 쓸 수 없는 문자를 _ 로 바꾼다. (경로 구분자 등으로 폴더 밖에 쓰는 것을 막는다)
func safeName(s string) string {
	out := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return '_'
	}, strings.TrimSpace(s))
	if strings.Trim(out, "_") == "" {
		return "dossier"
	}
	return out
}
