package envfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoad(t *testing.T) {
	p := filepath.Join(t.TempDir(), ".env")
	body := "# 주석\n\nA_PLAIN=abc\nexport B_EXPORT=x y\nC_QUOTED=\"따옴표 값\"\nD_SINGLE='s'\nE_EMPTY=\nF_EQ=a=b\nG_KEEP=file\n줄이 이상함\n=novalue\n  H_SPACE = padded  \n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("G_KEEP", "shell") // 이미 있는 값은 덮어쓰지 않는다
	for _, k := range []string{"A_PLAIN", "B_EXPORT", "C_QUOTED", "D_SINGLE", "E_EMPTY", "F_EQ", "H_SPACE"} {
		os.Unsetenv(k)
		t.Cleanup(func() { os.Unsetenv(k) })
	}
	if err := Load(p); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"A_PLAIN": "abc", "B_EXPORT": "x y", "C_QUOTED": "따옴표 값", "D_SINGLE": "s", "E_EMPTY": "", "F_EQ": "a=b", "G_KEEP": "shell", "H_SPACE": "padded"}
	for k, v := range want {
		if got := os.Getenv(k); got != v {
			t.Errorf("%s = %q (want %q)", k, got, v)
		}
	}
	if err := Load(filepath.Join(t.TempDir(), "없는파일")); err != nil {
		t.Errorf("없는 파일은 조용히 넘어가야 한다: %v", err)
	}
}
