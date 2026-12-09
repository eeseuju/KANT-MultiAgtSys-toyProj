package engine

import "context"

// Observer 는 그래프 실행을 밖에서 지켜보는 쪽이다(추적, 측정). 엔진은 누가 보는지 모른다.
// Start 는 일이 시작될 때 불리고, 그 일 안에서 쓸 ctx 와 끝났을 때 부를 함수를 돌려준다.
// kind 는 "graph"(Invoke/Resume 한 번), "node"(노드 하나, 병렬 갈래 하나) 이고 name 은 threadID 또는 노드 이름이다.
// 병렬 갈래는 고루틴 여러 개에서 동시에 불리므로 구현은 동시 호출에 안전해야 한다.
type Observer interface {
	Start(ctx context.Context, kind, name string) (context.Context, func(err error))
}

type observerKey struct{}

// WithObserver 는 ctx 에 관찰자를 넣는다. 그 ctx 로 부른 Invoke/Resume 과 그 안의 서브그래프, 병렬 갈래가 모두 같은 관찰자를 쓴다.
func WithObserver(ctx context.Context, o Observer) context.Context {
	return context.WithValue(ctx, observerKey{}, o)
}

// observe 는 관찰자가 없으면 아무것도 하지 않는다.
func observe(ctx context.Context, kind, name string) (context.Context, func(error)) {
	if o, ok := ctx.Value(observerKey{}).(Observer); ok && o != nil {
		return o.Start(ctx, kind, name)
	}
	return ctx, func(error) {}
}
