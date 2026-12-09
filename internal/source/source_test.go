package source

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalRead(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("안녕"), 0o644)
	l := Local{Root: dir}

	got, err := l.Read(context.Background(), "a.txt")
	if err != nil || got != "안녕" {
		t.Fatalf("읽기: %q %v", got, err)
	}
	if _, err := l.Read(context.Background(), "없는파일.txt"); err == nil {
		t.Fatal("없는 파일은 에러여야 함")
	}
}

func TestLocalRejectsEscape(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "resumes")
	os.Mkdir(root, 0o755)
	os.WriteFile(filepath.Join(parent, "secret.txt"), []byte("비밀"), 0o644)

	for _, name := range []string{"../secret.txt", filepath.Join(parent, "secret.txt")} {
		if got, err := (Local{Root: root}).Read(context.Background(), name); err == nil {
			t.Fatalf("%q 로 폴더 밖을 읽었다: %q", name, got)
		}
	}
}

func TestLocalTooLarge(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "big.txt"), []byte(strings.Repeat("a", maxTextBytes+1)), 0o644)
	if _, err := (Local{Root: dir}).Read(context.Background(), "big.txt"); err == nil {
		t.Fatal("크기 상한을 넘으면 에러여야 함")
	}
}

// minimalPDF 는 한 페이지짜리 아주 작은 PDF 를 만든다. content 는 페이지 내용(글자 그리기 명령)이다.
func minimalPDF(content string) []byte {
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

func TestLocalReadPDF(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.pdf"), minimalPDF("BT /F1 12 Tf 72 700 Td (Hello Resume) Tj ET"), 0o644)
	os.WriteFile(filepath.Join(dir, "B.PDF"), minimalPDF("BT /F1 12 Tf 72 700 Td (Upper Case Ext) Tj ET"), 0o644)
	l := Local{Root: dir}

	for name, want := range map[string]string{"a.pdf": "Hello Resume", "B.PDF": "Upper Case Ext"} {
		got, err := l.Read(context.Background(), name)
		if err != nil || !strings.Contains(got, want) {
			t.Fatalf("%s: %q %v", name, got, err)
		}
	}
}

func TestLocalPDFKorean(t *testing.T) {
	got, err := Local{Root: "../../testdata/resumes"}.Read(context.Background(), "sample.pdf")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"김하늘", "백엔드 개발자", "Go 서비스 운영", "Docker"} {
		if !strings.Contains(got, want) {
			t.Errorf("추출된 글자에 %q 가 없다:\n%s", want, got)
		}
	}
}

func TestLocalPDFErrors(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "empty.pdf"), minimalPDF(""), 0o644)                           // 글자 없음(스캔 PDF 흉내)
	os.WriteFile(filepath.Join(dir, "fake.pdf"), []byte("이건 PDF 가 아니다"), 0o644)                    // 이름만 pdf
	os.WriteFile(filepath.Join(dir, "cut.pdf"), minimalPDF("BT (x) Tj ET")[:100], 0o644)           // 잘린 파일
	os.WriteFile(filepath.Join(dir, "big.pdf"), []byte(strings.Repeat("a", maxPDFBytes+1)), 0o644) // 크기 초과
	l := Local{Root: dir}

	for name, want := range map[string]string{
		"empty.pdf": "글자가 없다",
		"fake.pdf":  "not a PDF",
		"cut.pdf":   "",
		"big.pdf":   "너무 크다",
	} {
		_, err := l.Read(context.Background(), name)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: 에러에 %q 가 있어야 함: %v", name, want, err)
		}
	}
}
