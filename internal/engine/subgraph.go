package engine

import (
	"context"
	"fmt"
)

// discardSaver 는 아무것도 저장하지 않는 Checkpointer 다. 서브그래프의 안쪽 실행에 쓴다.
type discardSaver struct{}

func (discardSaver) Save(ctx context.Context, cp Checkpoint) error { return nil }
func (discardSaver) LoadLatest(ctx context.Context, threadID string) (*Checkpoint, error) {
	return nil, nil
}
func (discardSaver) List(ctx context.Context, threadID string) ([]Checkpoint, error) {
	return nil, nil
}

// AddSubgraph 는 안쪽 그래프(inner)를 바깥 그래프의 노드 하나로 등록한다.
// toInner 는 바깥 상태에서 안쪽 입력을 만들고, fromInner 는 안쪽 결과에서 바깥 상태의 변경분(patch)을 만든다.
// 안쪽 실행의 체크포인트는 남기지 않는다. 서브그래프 전체가 바깥에서는 노드 1개이고, 이어서 실행(Resume) 하면 처음부터 다시 돈다.
func AddSubgraph[S, T any](
	g *Graph[S],
	name string,
	inner *Graph[T],
	toInner func(S) T,
	fromInner func(T) S,
) {
	c, err := inner.Compile(discardSaver{})
	if err != nil {
		g.errs = append(g.errs, fmt.Errorf("서브그래프 %q: %w", name, err))
		return
	}
	g.AddNode(name, func(ctx context.Context, s S) (S, error) {
		out, err := c.Invoke(ctx, "subgraph", toInner(s))
		if err != nil {
			var zero S
			return zero, fmt.Errorf("서브그래프: %w", err)
		}
		return fromInner(out), nil
	})
}
