package publish

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestFilePublish(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	path, err := File{Dir: dir}.Publish(context.Background(), Dossier{Applicant: "김하늘", Markdown: "# 결과"})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(path) != dir || filepath.Base(path) != "김하늘.md" {
		t.Fatalf("경로: %s", path)
	}
	if b, _ := os.ReadFile(path); string(b) != "# 결과" {
		t.Fatalf("내용: %q", b)
	}
}

func TestSafeName(t *testing.T) {
	cases := map[string]string{
		"김하늘":         "김하늘",
		"../../etc/x": "______etc_x",
		"a b":         "a_b",
		"":            "dossier",
		"///":         "dossier",
	}
	for in, want := range cases {
		if got := safeName(in); got != want {
			t.Errorf("safeName(%q) = %q, 기대 %q", in, got, want)
		}
	}
}

func TestPublishCannotEscapeDir(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "out")
	path, err := File{Dir: dir}.Publish(context.Background(), Dossier{Applicant: "../escape", Markdown: "x"})
	if err != nil || filepath.Dir(path) != dir {
		t.Fatalf("폴더 밖에 썼다: %s %v", path, err)
	}
}
