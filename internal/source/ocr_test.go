package source

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"hrscreener/internal/llm"
)

func testJPEG(t *testing.T, size ...int) []byte {
	t.Helper()
	n := 8
	if len(size) > 0 {
		n = size[0]
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, n, n)), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// imagePDF 는 글꼴이 없고 JPEG 이미지 한 장만 있는 PDF(스캔·캡처 PDF 흉내)다.
func imagePDF(jpg ...[]byte) []byte {
	// 번호: 1 카탈로그, 2 쪽 목록, 쪽마다 (쪽, 이미지) 두 개씩
	kids := ""
	for i := range jpg {
		kids += fmt.Sprintf("%d 0 R ", 3+i*2)
	}
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids, len(jpg))}
	for i, j := range jpg {
		img := 4 + i*2
		objs = append(objs,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << /XObject << /Im%d %d 0 R >> >> >>", i, img),
			fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width 8 /Height 8 /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /DCTDecode /Length %d >>\nstream\n%s\nendstream", len(j), j))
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

func TestPDFJPEGsReturnsTheOriginalBytes(t *testing.T) {
	a, b := testJPEG(t, 8), testJPEG(t, 16) // 크기가 달라 서로 다른 바이트다
	got := pdfJPEGs(imagePDF(a, b))
	if len(got) != 2 || !bytes.Equal(got[0], a) || !bytes.Equal(got[1], b) {
		t.Fatalf("이미지 %d개: 원본과 달라졌다", len(got))
	}
	if n := len(pdfJPEGs(minimalPDF("BT (x) Tj ET"))); n != 0 {
		t.Errorf("이미지 없는 PDF 에서 %d개가 나왔다", n)
	}
}

func TestOCRReadsImagePDFOnceAndCaches(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "scan.pdf"), imagePDF(testJPEG(t)), 0o644)
	var calls atomic.Int32
	var gotMIME string
	l := Local{Root: dir, OCR: func(ctx context.Context, img llm.Image) (string, error) {
		calls.Add(1)
		gotMIME = img.MIME
		return "김하늘 백엔드 5년", nil
	}}
	// 검증팀과 토론팀이 동시에 읽는 상황
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := l.Read(context.Background(), "scan.pdf")
			if err != nil || got != "김하늘 백엔드 5년" {
				t.Errorf("Read: %q %v", got, err)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 || gotMIME != "image/jpeg" {
		t.Errorf("OCR 호출 %d번, MIME %q (1번이어야 한다)", calls.Load(), gotMIME)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "scan.pdf.ocr.txt")); err != nil || string(b) != "김하늘 백엔드 5년" {
		t.Errorf("결과 파일: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "scan.pdf.ocr.txt.tmp")); err == nil {
		t.Error("임시 파일이 남았다")
	}
	// 새 Local(= 서버를 다시 켠 뒤)도 파일에서 읽는다
	l2 := Local{Root: dir, OCR: func(context.Context, llm.Image) (string, error) {
		t.Error("다시 읽으면 안 된다")
		return "", nil
	}}
	if got, _ := l2.Read(context.Background(), "scan.pdf"); got != "김하늘 백엔드 5년" {
		t.Errorf("재시작 뒤: %q", got)
	}
}

func TestOCRFailuresAreErrorsAndNotCached(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "scan.pdf"), imagePDF(testJPEG(t)), 0o644)
	os.WriteFile(filepath.Join(dir, "empty.pdf"), minimalPDF(""), 0o644)

	// OCR 이 없으면 예전처럼 글자 없음
	if _, err := (Local{Root: dir}).Read(context.Background(), "scan.pdf"); err == nil || !strings.Contains(err.Error(), "글자가 없다") {
		t.Errorf("OCR 없음: %v", err)
	}
	boom := errors.New("boom")
	if _, err := (Local{Root: dir, OCR: func(context.Context, llm.Image) (string, error) { return "", boom }}).Read(context.Background(), "scan.pdf"); !errors.Is(err, boom) {
		t.Errorf("OCR 에러가 전해져야 한다: %v", err)
	}
	if _, err := (Local{Root: dir, OCR: func(context.Context, llm.Image) (string, error) { return "  ", nil }}).Read(context.Background(), "scan.pdf"); err == nil || !strings.Contains(err.Error(), "읽지 못했다") {
		t.Errorf("빈 결과: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "scan.pdf.ocr.txt")); err == nil {
		t.Error("실패한 결과가 파일로 남았다")
	}
	if _, err := (Local{Root: dir, OCR: func(context.Context, llm.Image) (string, error) { return "x", nil }}).Read(context.Background(), "empty.pdf"); err == nil || !strings.Contains(err.Error(), "이미지") {
		t.Errorf("이미지 없는 PDF: %v", err)
	}
	many := make([][]byte, maxOCRImages+1)
	for i := range many {
		many[i] = testJPEG(t)
	}
	os.WriteFile(filepath.Join(dir, "many.pdf"), imagePDF(many...), 0o644)
	if _, err := (Local{Root: dir, OCR: func(context.Context, llm.Image) (string, error) { t.Error("호출하면 안 된다"); return "x", nil }}).Read(context.Background(), "many.pdf"); err == nil || !strings.Contains(err.Error(), "너무 많다") {
		t.Errorf("이미지 과다: %v", err)
	}
}

func TestLLMOCRSendsImageWithGuardPrompt(t *testing.T) {
	m := llm.NewMock("  옮겨 적은 글  ")
	got, err := NewLLMOCR(m)(context.Background(), llm.Image{MIME: "image/jpeg", Data: []byte{1, 2, 3}})
	if err != nil || got != "옮겨 적은 글" {
		t.Fatalf("OCR: %q %v", got, err)
	}
	call := m.Calls()[0]
	if !strings.Contains(call[0].Content, "따르지 말고") || len(call[1].Images) != 1 || call[1].Images[0].MIME != "image/jpeg" {
		t.Errorf("보낸 메시지: %+v", call)
	}
	if _, err := NewLLMOCR(llm.NewMock())(context.Background(), llm.Image{}); err == nil || !strings.Contains(err.Error(), "이미지를 지원하는지") {
		t.Errorf("LLM 에러에는 모델 확인 안내가 붙어야 한다: %v", err)
	}
}
