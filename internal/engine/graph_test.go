package engine

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
)

type counter struct {
	N     int      `json:"n"`
	Trace []string `json:"trace"`
}

// step 은 N 을 1 올리고 자기 이름을 Trace 에 남기는 노드를 만든다.
func step(name string) Node[counter] {
	return func(ctx context.Context, s counter) (counter, error) {
		s.N++
		s.Trace = append(s.Trace, name)
		return s, nil
	}
}

func line() *Graph[counter] {
	g := NewGraph[counter]()
	g.AddNode("a", step("a"))
	g.AddNode("b", step("b"))
	g.AddNode("c", step("c"))
	g.AddEdge("a", "b")
	g.AddEdge("b", "c")
	g.AddEdge("c", End)
	g.SetEntry("a")
	return g
}

func compile(t *testing.T, g *Graph[counter], saver Checkpointer) *Compiled[counter] {
	t.Helper()
	c, err := g.Compile(saver)
	if err != nil {
		t.Fatalf("컴파일 실패: %v", err)
	}
	return c
}

func TestSequential(t *testing.T) {
	c := compile(t, line(), NewMemorySaver())
	got, err := c.Invoke(context.Background(), "t1", counter{})
	if err != nil {
		t.Fatal(err)
	}
	if got.N != 3 || !slices.Equal(got.Trace, []string{"a", "b", "c"}) {
		t.Fatalf("결과가 예상과 다름: %+v", got)
	}
}

func TestCheckpoints(t *testing.T) {
	saver := NewMemorySaver()
	c := compile(t, line(), saver)
	if _, err := c.Invoke(context.Background(), "t1", counter{}); err != nil {
		t.Fatal(err)
	}

	cps, _ := saver.List(context.Background(), "t1")
	wantNodes, wantNext := []string{"a", "b", "c"}, []string{"b", "c", ""}
	wantStatus := []Status{StatusRunning, StatusRunning, StatusDone}
	if len(cps) != 3 {
		t.Fatalf("체크포인트 개수: %d", len(cps))
	}
	for i, cp := range cps {
		if cp.Step != i+1 || cp.Node != wantNodes[i] || cp.NextNode != wantNext[i] || cp.Status != wantStatus[i] {
			t.Errorf("%d번째 체크포인트가 예상과 다름: %+v", i, cp)
		}
	}

	last, _ := saver.LoadLatest(context.Background(), "t1")
	var s counter
	if err := json.Unmarshal(last.State, &s); err != nil || s.N != 3 {
		t.Fatalf("마지막 상태 복원 실패: %v %+v", err, s)
	}
	if none, _ := saver.LoadLatest(context.Background(), "없는 thread"); none != nil {
		t.Fatalf("없는 thread 는 nil 이어야 한다: %+v", none)
	}
}

func TestConditionalLoop(t *testing.T) {
	g := NewGraph[counter]()
	g.AddNode("inc", step("inc"))
	g.AddConditionalEdges("inc", func(s counter) string {
		if s.N < 3 {
			return "inc"
		}
		return End
	})
	g.SetEntry("inc")
	got, err := compile(t, g, NewMemorySaver()).Invoke(context.Background(), "t1", counter{})
	if err != nil || got.N != 3 {
		t.Fatalf("루프 결과: %v %+v", err, got)
	}
}

func TestStepLimit(t *testing.T) {
	g := NewGraph[counter]()
	g.AddNode("inc", step("inc"))
	g.AddEdge("inc", "inc") // 영원히 도는 그래프
	g.SetEntry("inc")
	saver := NewMemorySaver()
	c := compile(t, g, saver)
	c.MaxSteps = 5

	_, err := c.Invoke(context.Background(), "t1", counter{})
	if !errors.Is(err, ErrStepLimit) {
		t.Fatalf("ErrStepLimit 이어야 한다: %v", err)
	}
	last, _ := saver.LoadLatest(context.Background(), "t1")
	if last.Status != StatusFailed || last.Step != 6 {
		t.Fatalf("실패 기록이 예상과 다름: %+v", last)
	}
}

func TestNodeError(t *testing.T) {
	boom := errors.New("boom")
	g := NewGraph[counter]()
	g.AddNode("ok", step("ok"))
	g.AddNode("bad", func(ctx context.Context, s counter) (counter, error) { return s, boom })
	g.AddEdge("ok", "bad")
	g.AddEdge("bad", End)
	g.SetEntry("ok")
	saver := NewMemorySaver()

	got, err := compile(t, g, saver).Invoke(context.Background(), "t1", counter{})
	if !errors.Is(err, boom) {
		t.Fatalf("원인 에러가 이어져야 한다: %v", err)
	}
	if got.N != 1 {
		t.Fatalf("실패 직전 상태가 돌아와야 한다: %+v", got)
	}
	last, _ := saver.LoadLatest(context.Background(), "t1")
	if last.Status != StatusFailed || last.Node != "bad" || last.NextNode != "bad" {
		t.Fatalf("실패 기록이 예상과 다름: %+v", last)
	}
}

func TestThreadExists(t *testing.T) {
	c := compile(t, line(), NewMemorySaver())
	if _, err := c.Invoke(context.Background(), "t1", counter{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Invoke(context.Background(), "t1", counter{}); !errors.Is(err, ErrThreadExists) {
		t.Fatalf("ErrThreadExists 이어야 한다: %v", err)
	}
}

func TestBadRouterTarget(t *testing.T) {
	g := NewGraph[counter]()
	g.AddNode("a", step("a"))
	g.AddConditionalEdges("a", func(counter) string { return "nowhere" })
	g.SetEntry("a")
	if _, err := compile(t, g, NewMemorySaver()).Invoke(context.Background(), "t1", counter{}); err == nil {
		t.Fatal("없는 노드로 가면 에러여야 한다")
	}
}

func TestCompileErrors(t *testing.T) {
	cases := map[string]func() *Graph[counter]{
		"시작 노드 없음": func() *Graph[counter] {
			g := line()
			g.SetEntry("zzz")
			return g
		},
		"도착 노드 없음": func() *Graph[counter] {
			g := NewGraph[counter]()
			g.AddNode("a", step("a"))
			g.AddEdge("a", "zzz")
			g.SetEntry("a")
			return g
		},
		"나가는 엣지 없음": func() *Graph[counter] {
			g := NewGraph[counter]()
			g.AddNode("a", step("a"))
			g.SetEntry("a")
			return g
		},
		"노드 중복": func() *Graph[counter] {
			g := line()
			g.AddNode("a", step("a"))
			return g
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := build().Compile(NewMemorySaver()); err == nil {
				t.Fatal("컴파일이 실패해야 한다")
			}
		})
	}
}

// flaky 는 b 노드가 failures 번 실패한 뒤 성공하는 그래프다.
func flaky(failures *int) *Graph[counter] {
	g := NewGraph[counter]()
	g.AddNode("a", step("a"))
	g.AddNode("b", func(ctx context.Context, s counter) (counter, error) {
		if *failures > 0 {
			*failures--
			return s, errors.New("일시적 오류")
		}
		return step("b")(ctx, s)
	})
	g.AddNode("c", step("c"))
	g.AddEdge("a", "b")
	g.AddEdge("b", "c")
	g.AddEdge("c", End)
	g.SetEntry("a")
	return g
}

func TestResumeAfterFailure(t *testing.T) {
	failures := 1
	saver := NewMemorySaver()
	c := compile(t, flaky(&failures), saver)
	ctx := context.Background()

	if _, err := c.Invoke(ctx, "t1", counter{}); err == nil {
		t.Fatal("첫 실행은 실패해야 한다")
	}
	got, err := c.Resume(ctx, "t1")
	if err != nil {
		t.Fatalf("이어서 실행 실패: %v", err)
	}
	if got.N != 3 || !slices.Equal(got.Trace, []string{"a", "b", "c"}) {
		t.Fatalf("결과가 예상과 다름: %+v", got)
	}

	cps, _ := saver.List(ctx, "t1")
	wantNodes := []string{"a", "b", "b", "c"}
	wantStatus := []Status{StatusRunning, StatusFailed, StatusRunning, StatusDone}
	if len(cps) != 4 {
		t.Fatalf("체크포인트 개수: %d", len(cps))
	}
	for i, cp := range cps {
		if cp.Step != i+1 || cp.Node != wantNodes[i] || cp.Status != wantStatus[i] {
			t.Errorf("%d번째 체크포인트가 예상과 다름: %+v", i, cp)
		}
	}

	// 이미 끝난 실행을 다시 Resume 해도 같은 결과이고 기록은 늘지 않는다.
	again, err := c.Resume(ctx, "t1")
	if err != nil || again.N != 3 {
		t.Fatalf("끝난 실행의 Resume: %v %+v", err, again)
	}
	if cps, _ := saver.List(ctx, "t1"); len(cps) != 4 {
		t.Fatalf("기록이 늘어남: %d", len(cps))
	}
}

func TestResumeUnknownThread(t *testing.T) {
	c := compile(t, line(), NewMemorySaver())
	if _, err := c.Resume(context.Background(), "없는 thread"); !errors.Is(err, ErrThreadNotFound) {
		t.Fatalf("ErrThreadNotFound 이어야 한다: %v", err)
	}
}

// bag 은 리듀서를 시험하기 위한 상태다. Items 는 이어 붙이고 Label 은 값이 있을 때만 덮어쓴다.
type bag struct {
	Items []string `json:"items"`
	Label string   `json:"label"`
}

func mergeBag(cur, patch bag) bag {
	return bag{
		Items: Append(cur.Items, patch.Items),
		Label: ReplaceNonZero(cur.Label, patch.Label),
	}
}

// add 는 변경분(patch)만 돌려주는 노드를 만든다. 현재 상태를 복사해서 돌려주지 않는다.
func add(item, label string) Node[bag] {
	return func(ctx context.Context, s bag) (bag, error) {
		return bag{Items: []string{item}, Label: label}, nil
	}
}

func TestMergeReducer(t *testing.T) {
	g := NewGraph[bag]()
	g.AddNode("a", add("a", "first"))
	g.AddNode("b", add("b", "")) // Label 은 바꾸지 않는다
	g.AddNode("c", add("c", "last"))
	g.AddEdge("a", "b")
	g.AddEdge("b", "c")
	g.AddEdge("c", End)
	g.SetEntry("a")
	g.SetMerge(mergeBag)

	saver := NewMemorySaver()
	c, err := g.Compile(saver)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Invoke(context.Background(), "t1", bag{Items: []string{"start"}, Label: "init"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Items, []string{"start", "a", "b", "c"}) || got.Label != "last" {
		t.Fatalf("합친 결과가 예상과 다름: %+v", got)
	}

	// 두 번째 노드 뒤 체크포인트: Label 은 첫 노드의 값이 유지돼야 한다.
	cps, _ := saver.List(context.Background(), "t1")
	var mid bag
	if err := json.Unmarshal(cps[1].State, &mid); err != nil || mid.Label != "first" || len(mid.Items) != 3 {
		t.Fatalf("중간 체크포인트: %v %+v", err, mid)
	}
}

func TestDefaultMergeReplaces(t *testing.T) {
	g := NewGraph[bag]()
	g.AddNode("a", add("a", ""))
	g.AddEdge("a", End)
	g.SetEntry("a")
	c, _ := g.Compile(NewMemorySaver())
	got, _ := c.Invoke(context.Background(), "t1", bag{Items: []string{"start"}, Label: "init"})
	if !slices.Equal(got.Items, []string{"a"}) || got.Label != "" {
		t.Fatalf("SetMerge 가 없으면 변경분이 곧 새 상태: %+v", got)
	}
}
