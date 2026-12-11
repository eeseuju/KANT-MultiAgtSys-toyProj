// [범용 기반] Package engine 은 심사 도메인을 모르는 범용 그래프 엔진이다.
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// End 는 "여기서 끝"을 뜻하는 특별한 노드 이름.
const End = "__end__"

var (
	ErrStepLimit      = errors.New("실행 단계 한도를 넘었다")
	ErrThreadExists   = errors.New("이미 기록이 있는 thread 다")
	ErrThreadNotFound = errors.New("기록이 없는 thread 다")
)

// Node 는 상태를 받아 변경분(patch)을 돌려주는 함수. SetMerge 가 없으면 변경분이 곧 새 상태다.
type Node[S any] func(ctx context.Context, state S) (S, error)

// Router 는 상태를 보고 다음 노드 이름(또는 End)을 고르는 함수.
type Router[S any] func(state S) string

type edge[S any] struct {
	to     string    // 고정 엣지의 도착지
	router Router[S] // 조건부 엣지면 이 함수가 도착지를 고른다
}

func (e edge[S]) next(state S) string {
	if e.router != nil {
		return e.router(state)
	}
	return e.to
}

// Graph 는 컴파일 전의 그래프 설계도.
type Graph[S any] struct {
	nodes     map[string]Node[S]
	edges     map[string]edge[S]
	entry     string
	errs      []error
	merge     MergeFunc[S]
	parallels map[string][]branch[S]
}

func NewGraph[S any]() *Graph[S] {
	return &Graph[S]{nodes: map[string]Node[S]{}, edges: map[string]edge[S]{}}
}

func (g *Graph[S]) SetMerge(f MergeFunc[S]) { g.merge = f }

func (g *Graph[S]) AddNode(name string, n Node[S]) {
	if name == End {
		g.errs = append(g.errs, fmt.Errorf("노드 이름으로 %q 를 쓸 수 없다", End))
		return
	}
	if _, dup := g.nodes[name]; dup {
		g.errs = append(g.errs, fmt.Errorf("노드 %q 가 두 번 등록됐다", name))
		return
	}
	g.nodes[name] = n
}

// AddEdge 는 from 다음에 항상 to 로 간다.
func (g *Graph[S]) AddEdge(from, to string) { g.setEdge(from, edge[S]{to: to}) }

// AddConditionalEdges 는 from 다음에 router 가 고른 곳으로 간다.
func (g *Graph[S]) AddConditionalEdges(from string, r Router[S]) {
	g.setEdge(from, edge[S]{router: r})
}

func (g *Graph[S]) setEdge(from string, e edge[S]) {
	if _, dup := g.edges[from]; dup {
		g.errs = append(g.errs, fmt.Errorf("노드 %q 에서 나가는 엣지가 두 번 등록됐다", from))
		return
	}
	g.edges[from] = e
}

func (g *Graph[S]) SetEntry(name string) { g.entry = name }

// Compiled 는 검사를 마친 실행 가능한 그래프.
type Compiled[S any] struct {
	nodes     map[string]Node[S]
	edges     map[string]edge[S]
	entry     string
	saver     Checkpointer
	MaxSteps  int // 한 번의 Invoke 에서 실행할 노드 수의 상한 (무한 루프 방지)
	merge     MergeFunc[S]
	parallels map[string][]branch[S]
}

// Compile 은 설계도를 검사하고 실행 가능한 그래프를 만든다.
func (g *Graph[S]) Compile(saver Checkpointer) (*Compiled[S], error) {
	errs := append([]error(nil), g.errs...)
	if _, ok := g.nodes[g.entry]; !ok {
		errs = append(errs, fmt.Errorf("시작 노드 %q 가 없다", g.entry))
	}
	for name := range g.nodes {
		if _, ok := g.edges[name]; !ok {
			errs = append(errs, fmt.Errorf("노드 %q 에서 나가는 엣지가 없다", name))
		}
	}
	for from, e := range g.edges {
		if _, ok := g.nodes[from]; !ok {
			errs = append(errs, fmt.Errorf("엣지의 출발 노드 %q 가 없다", from))
		}
		if e.router == nil && e.to != End {
			if _, ok := g.nodes[e.to]; !ok {
				errs = append(errs, fmt.Errorf("엣지 %q -> %q 의 도착 노드가 없다", from, e.to))
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	merge := g.merge
	if merge == nil {
		merge = replace[S]
	}
	return &Compiled[S]{nodes: g.nodes, edges: g.edges, entry: g.entry, saver: saver, merge: merge, parallels: g.parallels, MaxSteps: 25}, nil

}

// Invoke 는 새 실행(thread)을 시작 노드부터 끝까지 돌린다.
func (c *Compiled[S]) Invoke(ctx context.Context, threadID string, state S) (out S, err error) {
	ctx, done := observe(ctx, "graph", threadID)
	defer func() { done(err) }()
	prev, err := c.saver.LoadLatest(ctx, threadID)
	if err != nil {
		return state, err
	}
	if prev != nil {
		return state, fmt.Errorf("thread %q: %w", threadID, ErrThreadExists)
	}
	return c.run(ctx, threadID, c.entry, 0, state)
}

// Resume 은 마지막 체크포인트에서 이어서 실행한다.
// 실패했거나 중간에 멈춘 실행은 "다음에 실행할 노드"부터 다시 돌고, 이미 끝난 실행은 마지막 상태를 그대로 돌려준다.
func (c *Compiled[S]) Resume(ctx context.Context, threadID string) (out S, err error) {
	ctx, done := observe(ctx, "graph", threadID)
	defer func() { done(err) }()
	var state S
	cp, err := c.saver.LoadLatest(ctx, threadID)
	if err != nil {
		return state, err
	}
	if cp == nil {
		return state, fmt.Errorf("thread %q: %w", threadID, ErrThreadNotFound)
	}
	if err := json.Unmarshal(cp.State, &state); err != nil {
		return state, fmt.Errorf("저장된 상태를 읽지 못했다: %w", err)
	}
	if cp.Status == StatusDone {
		return state, nil
	}
	return c.run(ctx, threadID, cp.NextNode, cp.Step, state)
}

// run 은 cur 노드부터 End 까지 돌린다. step 은 지금까지 저장된 체크포인트 번호다.
func (c *Compiled[S]) run(ctx context.Context, threadID, cur string, step int, state S) (S, error) {
	ran := 0 // 이번 호출에서 실행한 노드 수 (MaxStep 검사용)
	for cur != End {
		if ran >= c.MaxSteps {
			return state, c.fail(ctx, threadID, step+1, cur, state, ErrStepLimit)
		}

		var patch S
		var err error
		nctx, done := observe(ctx, "node", cur)
		if bs, ok := c.parallels[cur]; ok {
			patch, err = c.runParallel(nctx, threadID, cur, bs, &step, state)
		} else {
			patch, err = c.nodes[cur](nctx, state)
		}
		done(err)
		if err != nil {
			return state, c.fail(ctx, threadID, step+1, cur, state, fmt.Errorf("노드 %q: %w", cur, err))
		}
		state = c.merge(state, patch)

		next := c.edges[cur].next(state)
		if _, known := c.nodes[next]; next != End && !known {
			return state, c.fail(ctx, threadID, step+1, cur, state, fmt.Errorf("노드 %q 의 다음 노드 %q 가 없다", cur, next))
		}

		step++
		ran++
		status := StatusRunning
		nextName := next
		if next == End {
			status, nextName = StatusDone, ""
		}
		if err := c.save(ctx, threadID, step, cur, nextName, status, state); err != nil {
			return state, err
		}
		cur = next
	}
	return state, nil
}

func (c *Compiled[S]) save(ctx context.Context, threadID string, step int, node, next string, status Status, state S) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("상태를 JSON 으로 바꾸지 못했다: %w", err)
	}
	return c.saver.Save(ctx, Checkpoint{
		ThreadID: threadID, Step: step, Node: node, NextNode: next, Status: status, State: raw,
	})
}

// fail 은 실패 기록을 남기고 원래 에러(저장 실패가 있으면 함께)를 돌려준다.
// 실패 기록의 NextNode 는 다시 시도할 노드(실패한 노드)다.
func (c *Compiled[S]) fail(ctx context.Context, threadID string, step int, node string, state S, cause error) error {
	saveErr := c.save(ctx, threadID, step, node, node, StatusFailed, state)
	return errors.Join(cause, saveErr)
}

// MergeFunc 는 현재 상태에 노드의 변경분을 합쳐 새 상태를 만든다. 리듀서들을 모아 놓은 함수다.
type MergeFunc[S any] func(cur, patch S) S

// replace 는 기본 합치기: 변경분이 새 상태가 된다.
func replace[S any](cur, patch S) S { return patch }
