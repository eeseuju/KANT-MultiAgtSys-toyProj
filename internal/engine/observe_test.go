package engine

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
)

// recObserver 는 시작과 끝을 순서대로 적는다. 동시에 불리므로 잠근다.
type recObserver struct {
	mu     sync.Mutex
	events []string
}

type parentKey struct{}

func (o *recObserver) add(s string) {
	o.mu.Lock()
	o.events = append(o.events, s)
	o.mu.Unlock()
}

func (o *recObserver) Start(ctx context.Context, kind, name string) (context.Context, func(error)) {
	parent, _ := ctx.Value(parentKey{}).(string)
	me := kind + ":" + name
	o.add(fmt.Sprintf("start %s (부모 %q)", me, parent))
	return context.WithValue(ctx, parentKey{}, me), func(err error) {
		if err != nil {
			o.add("end " + me + " 실패")
		} else {
			o.add("end " + me)
		}
	}
}

type st struct{ N int }

func inc(_ context.Context, s st) (st, error) { return st{N: s.N + 1}, nil }

func TestObserverSeesGraphAndNodes(t *testing.T) {
	g := NewGraph[st]()
	g.AddNode("a", inc)
	g.AddNode("b", inc)
	g.AddEdge("a", "b")
	g.AddEdge("b", End)
	g.SetEntry("a")
	c, _ := g.Compile(NewMemorySaver())

	obs := &recObserver{}
	if _, err := c.Invoke(WithObserver(context.Background(), obs), "t1", st{}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		`start graph:t1 (부모 "")`,
		`start node:a (부모 "graph:t1")`, "end node:a",
		`start node:b (부모 "graph:t1")`, "end node:b",
		"end graph:t1",
	}
	if fmt.Sprint(obs.events) != fmt.Sprint(want) {
		t.Fatalf("got  %q\nwant %q", obs.events, want)
	}
}

func TestObserverSeesFailure(t *testing.T) {
	boom := errors.New("boom")
	g := NewGraph[st]()
	g.AddNode("a", func(context.Context, st) (st, error) { return st{}, boom })
	g.AddEdge("a", End)
	g.SetEntry("a")
	c, _ := g.Compile(NewMemorySaver())

	obs := &recObserver{}
	if _, err := c.Invoke(WithObserver(context.Background(), obs), "t1", st{}); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if got := obs.events[len(obs.events)-2:]; fmt.Sprint(got) != fmt.Sprint([]string{"end node:a 실패", "end graph:t1 실패"}) {
		t.Fatalf("실패가 노드와 그래프 둘 다에 전달돼야 함: %q", obs.events)
	}
}

// 관찰자가 없으면(ctx 에 안 넣으면) 아무 일도 없고 기존대로 돈다.
func TestNoObserverIsFine(t *testing.T) {
	g := NewGraph[st]()
	g.AddNode("a", inc)
	g.AddEdge("a", End)
	g.SetEntry("a")
	c, _ := g.Compile(NewMemorySaver())
	if got, err := c.Invoke(context.Background(), "t1", st{}); err != nil || got.N != 1 {
		t.Fatalf("%+v, %v", got, err)
	}
}

func TestObserverSeesParallelBranchesAndSubgraph(t *testing.T) {
	inner := NewGraph[st]()
	inner.AddNode("x", inc)
	inner.AddEdge("x", End)
	inner.SetEntry("x")

	g := NewGraph[st]()
	AddSubgraph(g, "sub", inner, func(s st) st { return s }, func(s st) st { return s })
	g.AddNode("plain", inc)
	AddParallel(g, "both", "sub", "plain")
	g.AddEdge("both", End)
	g.SetEntry("both")
	g.SetMerge(func(cur, patch st) st { return st{N: cur.N + patch.N} })
	c, _ := g.Compile(NewMemorySaver())

	obs := &recObserver{}
	if _, err := c.Invoke(WithObserver(context.Background(), obs), "t1", st{}); err != nil {
		t.Fatal(err)
	}
	has := func(s string) bool {
		for _, e := range obs.events {
			if e == s {
				return true
			}
		}
		return false
	}
	for _, s := range []string{
		`start node:both (부모 "graph:t1")`,
		`start node:sub (부모 "node:both")`,
		`start node:plain (부모 "node:both")`,
		`start graph:subgraph (부모 "node:sub")`, // 서브그래프 안쪽 실행의 threadID 는 "subgraph"
		`start node:x (부모 "graph:subgraph")`,
	} {
		if !has(s) {
			t.Errorf("없는 기록 %q\n전체: %q", s, obs.events)
		}
	}
}
