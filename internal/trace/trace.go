// [어댑터] Package trace 는 실행 추적의 뼈대다. 일(span)을 트리로 모아 Exporter 에게 넘기기만 하고, Langfuse 를 모른다.
// 기록하는 것은 이름, 시각, 성공·실패, 모델, 토큰 수, 프롬프트 이름뿐이다. 입력과 출력(이력서 본문, LLM 답)은 기록하지 않는다.
package trace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log"
	"sync"
	"time"
)

// Span 은 일 하나(그래프 실행, 노드, LLM 호출, 도구 호출)의 기록이다.
// 끝난 뒤에는 읽기 전용이다. 입력과 출력을 담는 필드는 일부러 없다.
type Span struct {
	TraceID   string
	SpanID    string
	ParentID  string // 비면 이 트레이스의 뿌리
	Kind      string // "graph", "node", "generation", "tool"
	Name      string
	Session   string // 같은 심사 한 건(threadID). 자식이 물려받는다
	StartTime time.Time
	EndTime   time.Time
	Err       string // 비면 성공

	Model        string
	InputTokens  int
	OutputTokens int
	HasUsage     bool
	PromptName   string
	Meta         map[string]string

	tracer *Tracer
}

// Exporter 는 끝난 트레이스 하나의 span 들을 밖으로 내보낸다.
type Exporter interface {
	Export(ctx context.Context, spans []*Span) error
}

// Tracer 는 span 을 모아 뿌리가 끝나면 Exporter 로 보낸다. 보내기는 뒤에서 하므로 심사를 늦추지 않는다.
// 내보내기에 실패해도 심사는 영향받지 않고, OnError 로 알리고 버린다.
type Tracer struct {
	exp     Exporter
	OnError func(error) // nil 이면 log 로 남긴다

	mu     sync.Mutex
	traces map[string][]*Span // 아직 뿌리가 안 끝난 트레이스
	wg     sync.WaitGroup
}

func New(exp Exporter) *Tracer { return &Tracer{exp: exp, traces: map[string][]*Span{}} }

type spanKey struct{}
type tracerKey struct{}

func newID(nBytes int) string {
	b := make([]byte, nBytes)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Start 는 일을 시작한다. ctx 에 Tracer 가 없으면 아무것도 하지 않고 nil 을 돌려주는데, nil Span 의 메서드는 모두 안전하다.
// ctx 에 진행 중인 span 이 있으면 그 자식이고, 없으면 새 트레이스의 뿌리다.
func Start(ctx context.Context, kind, name string) (context.Context, *Span) {
	t, _ := ctx.Value(tracerKey{}).(*Tracer)
	if t == nil {
		return ctx, nil
	}
	s := &Span{SpanID: newID(8), Kind: kind, Name: name, StartTime: time.Now(), tracer: t}
	if p, _ := ctx.Value(spanKey{}).(*Span); p != nil {
		s.TraceID, s.ParentID, s.Session = p.TraceID, p.SpanID, p.Session
	} else {
		s.TraceID = newID(16)
	}
	return context.WithValue(ctx, spanKey{}, s), s
}

// SetSession 은 이 span 과 이후 만드는 자식들에 심사 한 건의 이름(threadID)을 붙인다.
func (s *Span) SetSession(id string) {
	if s != nil {
		s.Session = id
	}
}

func (s *Span) SetModel(name string) {
	if s != nil {
		s.Model = name
	}
}

func (s *Span) SetUsage(input, output int) {
	if s != nil {
		s.InputTokens, s.OutputTokens, s.HasUsage = input, output, true
	}
}

func (s *Span) SetPrompt(name string) {
	if s != nil {
		s.PromptName = name
	}
}

// SetMeta 는 문자열 값 하나를 덧붙인다. 개인정보를 넣지 않는다.
func (s *Span) SetMeta(key, value string) {
	if s == nil {
		return
	}
	if s.Meta == nil {
		s.Meta = map[string]string{}
	}
	s.Meta[key] = value
}

// End 는 일을 끝낸다. err 가 nil 이 아니면 실패로 기록한다. 뿌리가 끝나면 트레이스 전체를 내보낸다.
func (s *Span) End(err error) {
	if s == nil {
		return
	}
	s.EndTime = time.Now()
	if err != nil {
		s.Err = err.Error()
	}
	s.tracer.finish(s)
}

func (t *Tracer) finish(s *Span) {
	t.mu.Lock()
	t.traces[s.TraceID] = append(t.traces[s.TraceID], s)
	var batch []*Span
	if s.ParentID == "" {
		batch = t.traces[s.TraceID]
		delete(t.traces, s.TraceID)
	}
	t.mu.Unlock()
	if batch != nil {
		t.wg.Add(1)
		go func() {
			defer t.wg.Done()
			t.export(context.Background(), batch)
		}()
	}
}

func (t *Tracer) export(ctx context.Context, batch []*Span) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := t.exp.Export(ctx, batch); err != nil {
		if t.OnError != nil {
			t.OnError(err)
		} else {
			log.Printf("추적을 내보내지 못해 버린다: %v", err)
		}
	}
}

// Close 는 진행 중인 내보내기를 기다리고, 뿌리가 끝나지 않은 채 남은 span 도 내보낸다. 프로그램을 끝내기 전에 부른다.
func (t *Tracer) Close(ctx context.Context) error {
	t.mu.Lock()
	var rest [][]*Span
	for id, spans := range t.traces {
		rest = append(rest, spans)
		delete(t.traces, id)
	}
	t.mu.Unlock()
	for _, b := range rest {
		t.export(ctx, b)
	}
	done := make(chan struct{})
	go func() { t.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return errors.New("추적 내보내기를 다 기다리지 못했다: " + ctx.Err().Error())
	}
}
