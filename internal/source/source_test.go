package source

import (
	"context"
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
	os.WriteFile(filepath.Join(dir, "big.txt"), []byte(strings.Repeat("a", maxResumeBytes+1)), 0o644)
	if _, err := (Local{Root: dir}).Read(context.Background(), "big.txt"); err == nil {
		t.Fatal("크기 상한을 넘으면 에러여야 함")
	}
}
