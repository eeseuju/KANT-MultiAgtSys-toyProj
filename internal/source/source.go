// Package source 는 이력서 원문을 가져오는 곳이다. 지금은 로컬 폴더, U14 에서 Google Drive 가 추가된다.
package source

import (
	"context"
	"fmt"
	"io"
	"os"
)

const maxResumeBytes = 1 << 20

// Source 는 이름(경로)으로 이력서 텍스트를 읽어 온다.
type Source interface {
	Read(ctx context.Context, name string) (string, error)
}

// Local 은 Root 폴더 안의 파일만 읽는다.
type Local struct {
	Root string
}

var _ Source = Local{}

func (l Local) Read(ctx context.Context, name string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// os.Root 는 "../" 나 심볼릭 링크로 Root 밖을 읽는 것을 막는다.
	root, err := os.OpenRoot(l.Root)
	if err != nil {
		return "", fmt.Errorf("이력서 폴더 열기 실패: %w", err)
	}
	defer root.Close()

	f, err := root.Open(name)
	if err != nil {
		return "", fmt.Errorf("이력서 열기 실패 %q: %w", name, err)
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxResumeBytes+1))
	if err != nil {
		return "", fmt.Errorf("이력서 읽기 실패 %q: %w", name, err)
	}
	if len(data) > maxResumeBytes {
		return "", fmt.Errorf("이력서 %q 가 너무 크다 (최대 %d 바이트)", name, maxResumeBytes)
	}
	return string(data), nil
}
