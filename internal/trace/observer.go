package trace

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"hrscreener/internal/engine"
	"hrscreener/internal/llm"
)

// Attach 는 ctx 에 Tracer 와 엔진 관찰자를 넣는다. 이 ctx 로 Invoke/Resume 을 부르면 그래프, 노드, 병렬 갈래가 자동으로 기록된다.
func (t *Tracer) Attach(ctx context.Context) context.Context {
	ctx = context.WithValue(ctx, tracerKey{}, t)
	return engine.WithObserver(ctx, observer{})
}

type observer struct{}

func (observer) Start(ctx context.Context, kind, name string) (context.Context, func(error)) {
	spanName := name
	_, hasParent := ctx.Value(spanKey{}).(*Span)
	if kind == "graph" {
		spanName = "graph"
		if hasParent {
			spanName = "subgraph" // 서브그래프 안쪽 실행(바깥 노드 안에서 다시 Invoke)
		}
	}
	ctx, s := Start(ctx, kind, spanName)
	if kind == "graph" && !hasParent {
		s.SetSession(name) // 뿌리 그래프의 이름이 threadID
	}
	return ctx, s.End
}

type promptKey struct{}

// WithPrompt 는 이어지는 LLM 호출이 어떤 프롬프트를 쓰는지 ctx 에 적어 둔다.
func WithPrompt(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, promptKey{}, name)
}

// WrapLlm 은 LLM 호출마다 generation span 을 남기는 llm.Llm 을 만든다. 추적이 꺼져 있으면(ctx 에 Tracer 가 없으면) 그대로 부른다.
// 메시지 내용과 답은 기록하지 않는다. 서버 오류는 상태 코드만 남긴다(응답 본문에 입력이 되돌아올 수 있다).
func WrapLlm(next llm.Llm) llm.Llm { return tracedLlm{next} }

type tracedLlm struct{ next llm.Llm }

func (l tracedLlm) Chat(ctx context.Context, msgs []llm.Message) (llm.Response, error) {
	name, _ := ctx.Value(promptKey{}).(string)
	spanName := "llm"
	if name != "" {
		spanName = "llm:" + strings.TrimSpace(name)
	}
	ctx, s := Start(ctx, "generation", spanName)
	s.SetPrompt(name)
	resp, err := l.next.Chat(ctx, msgs)
	if err == nil {
		s.SetModel(resp.Model)
		s.SetUsage(resp.Usage.InputTokens, resp.Usage.OutputTokens)
		s.End(nil)
		return resp, nil
	}
	var api *llm.APIError
	if errors.As(err, &api) {
		s.SetMeta("http_status", strconv.Itoa(api.StatusCode))
		s.End(fmt.Errorf("LLM 서버 오류: HTTP %d", api.StatusCode))
	} else {
		s.End(err)
	}
	return resp, err
}
