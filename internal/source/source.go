// [어댑터] Package source 는 이력서 원문을 가져오는 곳이다. 로컬 폴더의 파일을 읽는다. (Google Drive 파일의 글자는 mcpclient 가 가져온다)
package source

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ledongthuc/pdf"
)

const (
	maxTextBytes = 1 << 20  // .txt 파일 크기 상한
	maxPDFBytes  = 10 << 20 // .pdf 파일 크기 상한
)

// Source 는 이름(경로)으로 이력서 텍스트를 읽어 온다.
type Source interface {
	Read(ctx context.Context, name string) (string, error)
}

// Local 은 Root 폴더 안의 파일만 읽는다. .pdf 는 텍스트를 뽑아서, 그 외에는 텍스트 파일로 읽는다.
type Local struct {
	Root string
	OCR  OCR // 있으면 글자가 없는 이미지 PDF 를 이 함수로 읽는다. nil 이면 에러로 끝난다
}

var _ Source = Local{}

func (l Local) Read(ctx context.Context, name string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	isPDF := strings.EqualFold(filepath.Ext(name), ".pdf")
	limit := int64(maxTextBytes)
	if isPDF {
		limit = maxPDFBytes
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

	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return "", fmt.Errorf("이력서 읽기 실패 %q: %w", name, err)
	}
	if int64(len(data)) > limit {
		return "", fmt.Errorf("이력서 %q 가 너무 크다 (최대 %d 바이트)", name, limit)
	}
	if !isPDF {
		return string(data), nil
	}
	text, err := pdfText(data)
	if errors.Is(err, errNoText) && l.OCR != nil {
		text, err = l.ocrPDF(ctx, root, name, data)
	}
	if err != nil {
		return "", fmt.Errorf("PDF %q: %w", name, err)
	}
	return text, nil
}

var errNoText = errors.New("글자가 없다 (스캔한 이미지 PDF 일 수 있다)")

// pdfText 는 PDF 에서 글자를 뽑는다. 글자가 없으면(스캔한 이미지 등) 에러다.
func pdfText(data []byte) (text string, err error) {
	// 깨진 파일에서 라이브러리가 패닉을 낼 수 있어, 에러로 바꿔 돌려준다.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("해석 중 오류: %v", r)
		}
	}()
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	rd, err := r.GetPlainText()
	if err != nil {
		return "", err
	}
	b, err := io.ReadAll(io.LimitReader(rd, maxTextBytes+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxTextBytes {
		return "", fmt.Errorf("추출된 글자가 너무 많다 (최대 %d 바이트)", maxTextBytes)
	}
	text = strings.TrimSpace(string(b))
	if text == "" {
		return "", errNoText
	}
	return text, nil
}
