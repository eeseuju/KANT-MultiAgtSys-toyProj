package engine

import (
	"slices"
	"testing"
)

func TestAppendDoesNotMutate(t *testing.T) {
	cur := []string{"a"}
	got := Append(cur, []string{"b", "c"})
	if !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("이어 붙인 결과: %v", got)
	}
	if !slices.Equal(cur, []string{"a"}) {
		t.Fatalf("원본이 바뀌었다: %v", cur)
	}
	// 새 슬라이스에 쓰기해도 원본에 영향이 없어야 한다.
	got[0] = "x"
	if cur[0] != "a" {
		t.Fatalf("원본과 메모리를 공유한다: %v", cur)
	}
	if Append[string](nil, nil) != nil {
		t.Fatal("둘 다 비면 nil")
	}
}

func TestMergeMaps(t *testing.T) {
	cur := map[string]int{"a": 1, "b": 2}
	got := MergeMaps(cur, map[string]int{"b": 20, "c": 3})
	if len(got) != 3 || got["a"] != 1 || got["b"] != 20 || got["c"] != 3 {
		t.Fatalf("합친 결과: %v", got)
	}
	if cur["b"] != 2 || len(cur) != 2 {
		t.Fatalf("원본이 바뀌었다: %v", cur)
	}
	if MergeMaps[string, int](nil, nil) != nil {
		t.Fatal("둘 다 nil 이면 nil")
	}
	if got := MergeMaps(nil, map[string]int{"x": 1}); got["x"] != 1 {
		t.Fatalf("cur 가 nil 일 때: %v", got)
	}
}

func TestReplaceHelpers(t *testing.T) {
	if got := ReplaceNonZero("old", ""); got != "old" {
		t.Fatalf("제로 값이면 유지: %q", got)
	}
	if got := ReplaceNonZero("old", "new"); got != "new" {
		t.Fatalf("제로 값이 아니면 교체: %q", got)
	}
	if got := ReplaceNonZero(3, 0); got != 3 {
		t.Fatalf("0 은 제로 값: %d", got)
	}
	if got := ReplaceNonEmpty([]int{1}, nil); !slices.Equal(got, []int{1}) {
		t.Fatalf("빈 슬라이스면 유지: %v", got)
	}
	if got := ReplaceNonEmpty([]int{1}, []int{2, 3}); !slices.Equal(got, []int{2, 3}) {
		t.Fatalf("비어 있지 않으면 교체: %v", got)
	}
}
