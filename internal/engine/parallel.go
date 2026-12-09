package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
)

type branch[S any] struct {
	name string
	node Node[S]
}

// AddParallel 은 이미 등록한 노드들(branches)을 묶어 동시에 실행하는 노드 하나(name)로 만든다.
// 갈래 노드는 먼저 AddNode(또는 AddSubgraph)로 등록해야 하고, 묶이면 단독 노드로는 쓸 수 없다.
// 갈래는 모두 같은 입력 상태를 받고(읽기 전용으로 다뤄야 한다), 각자 변경분(patch)을 돌려준다.
// 변경분은 갈래를 적은 순서대로 합친다(끝난 순서가 아니다). 합치기 방법은 SetMerge 를 따른다.
// 체크포인트는 갈래가 끝날 때마다 1건(node = "name/갈래", state = 병렬 구간 시작 때의 상태, patch = 그 갈래의 변경분) 남고, 모두 합쳐지면 name 으로 1건이 더 남는다. 이어서 실행(Resume)하면 끝난 갈래는 건너뛴다.
func AddParallel[S any](g *Graph[S], name string, branches ...string) {
	if len(branches) < 2 {
		g.errs = append(g.errs, fmt.Errorf("병렬 노드 %q는 갈래가 2개 이상이어야 한다", name))
		return
	}
	seen := map[string]bool{}
	bs := make([]branch[S], 0, len(branches))
	for _, b := range branches {
		n, ok := g.nodes[b]
		if !ok || seen[b] {
			g.errs = append(g.errs, fmt.Errorf("병렬 노드 %q 의 갈래 %q 가 없거나 중복이다 (갈래는 먼저 등록해야 한다)", name, b))
			return
		}
		seen[b] = true
		bs = append(bs, branch[S]{name: b, node: n})
	}
	for _, b := range branches {
		delete(g.nodes, b)
	}
	g.AddNode(name, func(ctx context.Context, s S) (S, error) {
		var zero S
		return zero, fmt.Errorf("병렬 노드 %q 는 엔진이 직접 실행한다", name)
	})
	if g.parallels == nil {
		g.parallels = map[string][]branch[S]{}
	}
	g.parallels[name] = bs
}

// runParallel 은 갈래들을 고루틴으로 동시에 돌리고 변경분을 합쳐 돌려준다. step 은 갈래 기록을 남길 때마다 올라간다.
func (c *Compiled[S]) runParallel(ctx context.Context, threadID, name string, bs []branch[S], step *int, entry S) (S, error) {
	var zero S
	entryRaw, err := json.Marshal(entry)
	if err != nil {
		return zero, fmt.Errorf("상태를 JSON 으로 바꾸지 못했다: %w", err)
	}
	done, err := c.finishedBranches(ctx, threadID, name)
	if err != nil {
		return zero, err
	}

	patches := make([]S, len(bs))
	errs := make([]error, len(bs))
	for i, b := range bs {
		if raw, ok := done[b.name]; ok {
			if err := json.Unmarshal(raw, &patches[i]); err != nil {
				return zero, fmt.Errorf("저장된 갈래 %q 결과를 읽지 못했다: %w", b.name, err)
			}
		}
	}

	runCtx, cancel := context.WithCancel(ctx) // 한 갈래가 실패하면 나머지를 멈춘다
	defer cancel()
	var mu sync.Mutex // step 번호와 저장을 한 번에 하나씩 하게 한다
	var wg sync.WaitGroup
	for i, b := range bs {
		if _, ok := done[b.name]; ok {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			bctx, done := observe(runCtx, "node", b.name)
			patch, err := runBranch(bctx, b.node, entry)
			done(err)
			if err == nil {
				err = c.saveBranch(ctx, &mu, threadID, name, b.name, step, entryRaw, patch)
			}
			patches[i], errs[i] = patch, err // 칸이 서로 달라서 락이 필요 없다
			if err != nil {
				cancel()
			}
		}()
	}
	wg.Wait()

	// 에러는 "멈추라고 해서 생긴 취소"보다 진짜 원인을 먼저 고른다.
	var first error
	for i, err := range errs {
		if err == nil {
			continue
		}
		wrapped := fmt.Errorf("갈래 %q: %w", bs[i].name, err)
		if !errors.Is(err, context.Canceled) {
			return zero, wrapped
		}
		if first == nil {
			first = wrapped
		}
	}
	if first != nil {
		return zero, first
	}

	combined := zero
	for _, p := range patches {
		combined = c.merge(combined, p)
	}
	return combined, nil
}

// runBranch 는 갈래 노드를 부르되, 패닉이 나면 에러로 바꿔 돌려준다. (고루틴 안의 패닉은 프로그램 전체를 죽이기 때문이다)
func runBranch[S any](ctx context.Context, n Node[S], s S) (patch S, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("패닉: %v", r)
		}
	}()
	return n(ctx, s)
}

func (c *Compiled[S]) saveBranch(ctx context.Context, mu *sync.Mutex, threadID, name, branchName string, step *int, entryRaw []byte, patch S) error {
	raw, err := json.Marshal(patch)
	if err != nil {
		return fmt.Errorf("갈래 결과를 JSON 으로 바꾸지 못했다: %w", err)
	}
	mu.Lock()
	defer mu.Unlock()
	*step++
	return c.saver.Save(ctx, Checkpoint{
		ThreadID: threadID,
		Step:     *step,
		Node:     name + "/" + branchName,
		NextNode: name,
		Status:   StatusRunning,
		State:    entryRaw,
		Patch:    raw,
	})
}

// finishedBranches 는 이번 방문에서 이미 끝나 저장된 갈래들의 변경분을 찾는다.
// 마지막 기록부터 거꾸로, 이 병렬 노드의 갈래 기록(과 그 사이의 실패 기록)이 이어지는 동안만 본다.
// (병렬 노드를 여러 번 방문해도 이전 방문의 기록이 섞이지 않는다.)
func (c *Compiled[S]) finishedBranches(ctx context.Context, threadID, name string) (map[string]json.RawMessage, error) {
	rows, err := c.saver.List(ctx, threadID)
	if err != nil {
		return nil, err
	}
	out := map[string]json.RawMessage{}
	prefix := name + "/"
scan:
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		switch {
		case strings.HasPrefix(r.Node, prefix):
			if _, ok := out[r.Node[len(prefix):]]; !ok {
				out[r.Node[len(prefix):]] = r.Patch
			}
		case r.Node == name && r.Status == StatusFailed:
		default:
			break scan
		}
	}
	return out, nil
}
