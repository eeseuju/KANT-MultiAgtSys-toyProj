package llm

import (
	"context"
	"errors"
	"sync"
)

// ErrMockExhausted 는 준비한 답이 다 떨어졌는데 또 불렀을 때의 에러.
var ErrMockExhausted = errors.New("mock: 준비한 답이 없다")

// Mock 은 미리 준비한 답을 순서대로 돌려주는 가짜 LLM. 동시에 불러도 안전하다.
type Mock struct {
	mu      sync.Mutex
	replies []string
	calls   [][]Message
}

var _ Llm = (*Mock)(nil)

func NewMock(replies ...string) *Mock { return &Mock{replies: replies} }

func (m *Mock) Chat(ctx context.Context, msgs []Message) (Response, error) {
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, append([]Message(nil), msgs...))
	if len(m.replies) == 0 {
		return Response{}, ErrMockExhausted
	}
	text := m.replies[0]
	m.replies = m.replies[1:]

	in := 0
	for _, msg := range msgs {
		in += len([]rune(msg.Content))
	}
	// 가짜 토큰 수: 글자 수와 같다고 친다.
	return Response{Text: text, Model: "mock", Usage: Usage{InputTokens: in, OutputTokens: len([]rune(text))}}, nil
}

// Calls 는 지금까지 받은 호출들의 복사본이다. 테스트에서 "무엇을 물었는지" 확인할 때 쓴다.
func (m *Mock) Calls() [][]Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([][]Message(nil), m.calls...)
}
