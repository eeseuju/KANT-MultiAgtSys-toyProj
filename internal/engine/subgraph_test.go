package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// inner 는 서브그래프 안쪽 상태. 바깥(bag)과 다른 타입이다.
type inner struct {
	Words []string
}

func innerGraph(fail error) *Graph[inner] {
	g := NewGraph[inner]()
	g.AddNode("x", func(ctx context.Context, s inner) (inner, error) {
		return inner{Words: []string{"x"}}, nil
	})
	g.AddNode("y", func(ctx context.Context, s inner) (inner, error) {
		if fail != nil {
			return inner{}, fail
		}
		return inner{Words: []string{"y"}}, nil
	})
	g.AddEdge("x", "y")
	g.AddEdge("y", End)
	g.SetEntry("x")
	g.SetMerge(func(cur, patch inner) inner { return inner{Words: Append(cur.Words, patch.Words)} })
	return g
}

func outerWithSub(in *Graph[inner]) *Graph[bag] {
	g := NewGraph[bag]()
	g.AddNode("before", add("before", ""))
	AddSubgraph(g, "sub", in,
		func(b bag) inner { return inner{} }, // 안쪽은 빈 상태로 시작한다
		func(i inner) bag { return bag{Items: i.Words} },
	)
	g.AddNode("after", add("after", ""))
	g.AddEdge("before", "sub")
	g.AddEdge("sub", "after")
	g.AddEdge("after", End)
	g.SetEntry("before")
	g.SetMerge(mergeBag)
	return g
}

func TestSubgraph(t *testing.T) {
	saver := NewMemorySaver()
	c, err := outerWithSub(innerGraph(nil)).Compile(saver)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Invoke(context.Background(), "t1", bag{})
	if err != nil {
		t.Fatal(err)
	}
	// 안쪽 결과(x y)는 바깥의 변경분이 되어 리듀서(이어 붙이기)로 합쳐진다.
	// 안쪽 결과에 바깥 값을 그대로 담아 돌려주면 그 값이 두 번 붙으므로, 변경분만 돌려준다.
	want := []string{"before", "x", "y", "after"}
	if !slices.Equal(got.Items, want) {
		t.Fatalf("결과: %v, 기대 %v", got.Items, want)
	}
	// 안쪽 노드는 체크포인트에 안 보인다: before, sub, after 3개.
	cps, _ := saver.List(context.Background(), "t1")
	if len(cps) != 3 || cps[1].Node != "sub" {
		t.Fatalf("체크포인트: %+v", cps)
	}
}

func TestSubgraphCalledTwice(t *testing.T) {
	// 같은 서브그래프를 다른 thread 에서 두 번 불러도 안쪽 thread 충돌이 없어야 한다.
	c, _ := outerWithSub(innerGraph(nil)).Compile(NewMemorySaver())
	for _, id := range []string{"a", "b"} {
		if _, err := c.Invoke(context.Background(), id, bag{}); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
}

func TestSubgraphErrorPropagates(t *testing.T) {
	boom := errors.New("터졌다")
	saver := NewMemorySaver()
	c, _ := outerWithSub(innerGraph(boom)).Compile(saver)
	_, err := c.Invoke(context.Background(), "t1", bag{})
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), `"sub"`) || !strings.Contains(err.Error(), `"y"`) {
		t.Fatalf("원인과 노드 이름이 이어져야 함: %v", err)
	}
	cps, _ := saver.List(context.Background(), "t1")
	if last := cps[len(cps)-1]; last.Status != StatusFailed || last.NextNode != "sub" {
		t.Fatalf("바깥 실패 체크포인트는 서브그래프 노드를 가리킨다: %+v", last)
	}
}

func TestSubgraphCompileError(t *testing.T) {
	bad := NewGraph[inner]() // 시작 노드 없음
	_, err := outerWithSub(bad).Compile(NewMemorySaver())
	if err == nil || !strings.Contains(err.Error(), "sub") {
		t.Fatalf("안쪽 그래프의 컴파일 에러가 바깥 Compile 에서 드러나야 함: %v", err)
	}
}
