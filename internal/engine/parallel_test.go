package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func withTimeout(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// teamsGraph 는 before → teams(갈래들) → after 그래프를 만든다.
func teamsGraph(branches map[string]Node[bag], order ...string) *Graph[bag] {
	g := NewGraph[bag]()
	g.AddNode("before", add("before", ""))
	for _, name := range order {
		g.AddNode(name, branches[name])
	}
	AddParallel(g, "teams", order...)
	g.AddNode("after", add("after", ""))
	g.AddEdge("before", "teams")
	g.AddEdge("teams", "after")
	g.AddEdge("after", End)
	g.SetEntry("before")
	g.SetMerge(mergeBag)
	return g
}

func TestParallelRunsConcurrentlyAndMergesInOrder(t *testing.T) {
	fastDone := make(chan struct{})
	slow := func(ctx context.Context, s bag) (bag, error) {
		select { // fast 가 끝나기를 기다린다. 순서대로 실행하면 영원히 못 끝난다.
		case <-fastDone:
		case <-ctx.Done():
			return bag{}, ctx.Err()
		}
		return bag{Items: []string{"slow"}}, nil
	}
	fast := func(ctx context.Context, s bag) (bag, error) {
		close(fastDone)
		return bag{Items: []string{"fast"}}, nil
	}
	c, err := teamsGraph(map[string]Node[bag]{"slow": slow, "fast": fast}, "slow", "fast").Compile(NewMemorySaver())
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Invoke(withTimeout(t), "t1", bag{})
	if err != nil {
		t.Fatal(err)
	}
	// fast 가 먼저 끝났어도, 합치는 순서는 갈래를 적은 순서(slow, fast)다.
	if want := []string{"before", "slow", "fast", "after"}; !slices.Equal(got.Items, want) {
		t.Fatalf("결과: %v, 기대 %v", got.Items, want)
	}
}

func TestParallelCheckpointsPerBranch(t *testing.T) {
	saver := NewMemorySaver()
	c, _ := teamsGraph(map[string]Node[bag]{"a": add("a", ""), "b": add("b", "")}, "a", "b").Compile(saver)
	if _, err := c.Invoke(withTimeout(t), "t1", bag{}); err != nil {
		t.Fatal(err)
	}
	cps, _ := saver.List(context.Background(), "t1")
	if len(cps) != 5 { // before, teams/a, teams/b, teams, after
		t.Fatalf("체크포인트 %d개: %+v", len(cps), cps)
	}
	for i, cp := range cps {
		if cp.Step != i+1 {
			t.Errorf("step 이 1씩 늘어야 한다: %d 번째 = %d", i, cp.Step)
		}
	}
	branches := []string{cps[1].Node, cps[2].Node}
	slices.Sort(branches)
	if !slices.Equal(branches, []string{"teams/a", "teams/b"}) || cps[3].Node != "teams" || cps[4].Status != StatusDone {
		t.Fatalf("노드 이름: %v %q %s", branches, cps[3].Node, cps[4].Status)
	}
	if cps[1].Patch == nil || !strings.Contains(string(cps[1].State), `"items":["before"]`) {
		t.Fatalf("갈래 기록은 시작 상태(state)와 변경분(patch)을 가진다: %s / %s", cps[1].State, cps[1].Patch)
	}
	if cps[0].Patch != nil || cps[3].Patch != nil {
		t.Fatal("일반 기록에는 patch 가 없다")
	}
}

// parallelResumeScenario 는 한 갈래가 실패한 뒤 이어서 실행하면 끝난 갈래는 다시 돌지 않는지 확인한다.
func parallelResumeScenario(t *testing.T, saver Checkpointer, thread string) {
	t.Helper()
	var aCalls, bCalls atomic.Int32
	var bFails atomic.Bool
	bFails.Store(true)
	nodes := map[string]Node[bag]{
		"a": func(ctx context.Context, s bag) (bag, error) {
			aCalls.Add(1)
			return bag{Items: []string{"a"}}, nil
		},
		"b": func(ctx context.Context, s bag) (bag, error) {
			bCalls.Add(1)
			if bFails.Load() {
				return bag{}, errors.New("b 실패")
			}
			return bag{Items: []string{"b"}}, nil
		},
	}
	ctx := withTimeout(t)
	c, err := teamsGraph(nodes, "a", "b").Compile(saver)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Invoke(ctx, thread, bag{}); err == nil || !strings.Contains(err.Error(), `"b"`) {
		t.Fatalf("b 에서 실패해야 함: %v", err)
	}
	last, _ := saver.LoadLatest(ctx, thread)
	if last.Status != StatusFailed || last.NextNode != "teams" {
		t.Fatalf("실패 기록은 병렬 노드를 가리킨다: %+v", last)
	}

	bFails.Store(false)
	// 프로그램을 다시 켠 것처럼 그래프를 새로 만들어 이어서 실행한다.
	c2, _ := teamsGraph(nodes, "a", "b").Compile(saver)
	got, err := c2.Resume(ctx, thread)
	if err != nil {
		t.Fatalf("이어서 실행 실패: %v", err)
	}
	if want := []string{"before", "a", "b", "after"}; !slices.Equal(got.Items, want) {
		t.Fatalf("결과: %v, 기대 %v (끝난 갈래 a 의 결과가 복원돼야 함)", got.Items, want)
	}
	if aCalls.Load() != 1 || bCalls.Load() != 2 {
		t.Fatalf("a 는 1번, b 는 2번만 실행돼야 함: a=%d b=%d", aCalls.Load(), bCalls.Load())
	}
	// 같은 thread 의 step 번호는 겹치지 않고 계속 늘어야 한다.
	cps, _ := saver.List(ctx, thread)
	for i, cp := range cps {
		if cp.Step != i+1 {
			t.Fatalf("step 번호가 이어지지 않는다: %d 번째 = %d", i, cp.Step)
		}
	}
}

func TestParallelResumeSkipsFinishedBranch(t *testing.T) {
	parallelResumeScenario(t, NewMemorySaver(), "t1")
}

func TestParallelErrorCancelsSibling(t *testing.T) {
	nodes := map[string]Node[bag]{
		"boom": func(ctx context.Context, s bag) (bag, error) { return bag{}, errors.New("터졌다") },
		"wait": func(ctx context.Context, s bag) (bag, error) {
			<-ctx.Done() // 멈추라는 신호를 받아야 끝난다
			return bag{}, ctx.Err()
		},
	}
	c, _ := teamsGraph(nodes, "wait", "boom").Compile(NewMemorySaver())
	_, err := c.Invoke(withTimeout(t), "t1", bag{})
	// 진짜 원인(터졌다)이 취소 에러보다 먼저 보고돼야 한다.
	if err == nil || !strings.Contains(err.Error(), "터졌다") || !strings.Contains(err.Error(), `"boom"`) {
		t.Fatalf("에러: %v", err)
	}
}

func TestParallelPanicBecomesError(t *testing.T) {
	nodes := map[string]Node[bag]{
		"ok":  add("ok", ""),
		"bad": func(ctx context.Context, s bag) (bag, error) { panic("깨졌다") },
	}
	c, _ := teamsGraph(nodes, "ok", "bad").Compile(NewMemorySaver())
	_, err := c.Invoke(withTimeout(t), "t1", bag{})
	if err == nil || !strings.Contains(err.Error(), "패닉") || !strings.Contains(err.Error(), "깨졌다") {
		t.Fatalf("패닉이 에러로 바뀌어야 함: %v", err)
	}
}

func TestParallelRevisitDoesNotReuseOldBranches(t *testing.T) {
	var aCalls, bCalls atomic.Int32
	g := NewGraph[bag]()
	g.AddNode("a", func(ctx context.Context, s bag) (bag, error) {
		aCalls.Add(1)
		return bag{Items: []string{"a"}}, nil
	})
	g.AddNode("b", func(ctx context.Context, s bag) (bag, error) {
		bCalls.Add(1)
		return bag{Items: []string{"b"}}, nil
	})
	AddParallel(g, "teams", "a", "b")
	g.AddNode("check", add("check", ""))
	g.AddEdge("teams", "check")
	// check 다음에 teams 를 한 번 더 방문한다 (루프백).
	g.AddConditionalEdges("check", func(s bag) string {
		if len(s.Items) < 6 {
			return "teams"
		}
		return End
	})
	g.SetEntry("teams")
	g.SetMerge(mergeBag)
	c, err := g.Compile(NewMemorySaver())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Invoke(withTimeout(t), "t1", bag{}); err != nil {
		t.Fatal(err)
	}
	if aCalls.Load() != 2 || bCalls.Load() != 2 {
		t.Fatalf("두 번째 방문에서도 갈래가 다시 실행돼야 함: a=%d b=%d", aCalls.Load(), bCalls.Load())
	}
}

func TestAddParallelValidation(t *testing.T) {
	cases := map[string]func(g *Graph[bag]){
		"갈래 1개":     func(g *Graph[bag]) { g.AddNode("a", add("a", "")); AddParallel(g, "p", "a") },
		"없는 갈래":     func(g *Graph[bag]) { g.AddNode("a", add("a", "")); AddParallel(g, "p", "a", "zzz") },
		"같은 갈래 두 번": func(g *Graph[bag]) { g.AddNode("a", add("a", "")); AddParallel(g, "p", "a", "a") },
		"이미 묶인 갈래 재사용": func(g *Graph[bag]) {
			g.AddNode("a", add("a", ""))
			g.AddNode("b", add("b", ""))
			AddParallel(g, "p", "a", "b")
			AddParallel(g, "q", "a", "b")
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			g := NewGraph[bag]()
			build(g)
			g.AddNode("end", add("end", ""))
			g.AddEdge("end", End)
			g.SetEntry("end")
			if _, err := g.Compile(NewMemorySaver()); err == nil {
				t.Fatal("컴파일 에러여야 함")
			}
		})
	}
}
