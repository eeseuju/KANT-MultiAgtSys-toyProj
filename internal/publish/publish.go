// [어댑터] Package publish 는 심사 결과를 내보내는 곳이다. 파일과 Notion 데이터베이스로 내보낸다.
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
	ID        string // 접수 ID. 같은 이름의 지원자가 서로 덮어쓰지 않게 파일 이름에 붙는다
	Applicant string // 파일 이름에 쓰인다
	Markdown  string

	// 아래는 Notion 데이터베이스 열이다. 파일 발행기는 쓰지 않는다. 빈 값은 열을 비워 둔다.
	Role      string
	Decision  string
	Years     int
	Consensus bool
	Salary    string // 연봉 사전 검증 결과 한 문장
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
	name := safeName(d.Applicant)
	if d.ID != "" {
		name += "_" + safeName(d.ID)
	}
	path := filepath.Join(f.Dir, name+".md")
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
