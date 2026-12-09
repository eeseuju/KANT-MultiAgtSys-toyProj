package trace

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"hrscreener/internal/llm"
)

// fakeExp 는 내보내기를 기록한다.
type fakeExp struct {
	mu      sync.Mutex
	batches [][]*Span
	err     error
}

func (f *fakeExp) Export(_ context.Context, spans []*Span) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.batches = append(f.batches, spans)
	return f.err
}

func (f *fakeExp) all() []*Span {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*Span
	for _, b := range f.batches {
		out = append(out, b...)
	}
	return out
}

func closeOK(t *testing.T, tr *Tracer) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := tr.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestParentChildAndRoot(t *testing.T) {
	exp := &fakeExp{}
	tr := New(exp)
	ctx := tr.Attach(context.Background())

	ctx1, root := Start(ctx, "graph", "graph")
	ctx2, child := Start(ctx1, "node", "a")
	_, grand := Start(ctx2, "tool", "t")
	grand.End(nil)
	child.End(nil)
	root.End(nil)
	closeOK(t, tr)

	if len(exp.batches) != 1 || len(exp.batches[0]) != 3 {
		t.Fatalf("뿌리가 끝나면 트레이스 하나가 한 번에 나가야 함: %d 묶음", len(exp.batches))
	}
	if root.ParentID != "" || child.ParentID != root.SpanID || grand.ParentID != child.SpanID {
		t.Errorf("부모 관계가 틀림")
	}
	if child.TraceID != root.TraceID || grand.TraceID != root.TraceID || len(root.TraceID) != 32 || len(root.SpanID) != 16 {
		t.Errorf("ID: %q %q %q", root.TraceID, root.SpanID, child.TraceID)
	}
}

func TestSessionIsInherited(t *testing.T) {
	tr := New(&fakeExp{})
	ctx, root := Start(tr.Attach(context.Background()), "graph", "graph")
	root.SetSession("접수-1")
	_, child := Start(ctx, "node", "a")
	if child.Session != "접수-1" {
		t.Fatalf("session = %q", child.Session)
	}
}

func TestNoTracerIsNoop(t *testing.T) {
	ctx, s := Start(context.Background(), "node", "a")
	if s != nil || ctx == nil {
		t.Fatal("추적이 꺼져 있으면 nil span")
	}
	// nil span 의 모든 메서드가 안전해야 한다
	s.SetSession("x")
	s.SetModel("m")
	s.SetUsage(1, 2)
	s.SetPrompt("p")
	s.SetMeta("k", "v")
	s.End(errors.New("x"))
}

func TestErrorIsRecorded(t *testing.T) {
	exp := &fakeExp{}
	tr := New(exp)
	_, root := Start(tr.Attach(context.Background()), "graph", "graph")
	root.End(errors.New("boom"))
	closeOK(t, tr)
	if got := exp.all()[0].Err; got != "boom" {
		t.Fatalf("Err = %q", got)
	}
}

// 내보내기가 실패해도 심사에는 영향이 없고, 알림만 간다.
func TestExportFailureIsReportedNotFatal(t *testing.T) {
	exp := &fakeExp{err: errors.New("서버 죽음")}
	tr := New(exp)
	var mu sync.Mutex
	var got []error
	tr.OnError = func(err error) { mu.Lock(); got = append(got, err); mu.Unlock() }
	_, root := Start(tr.Attach(context.Background()), "graph", "graph")
	root.End(nil)
	closeOK(t, tr)
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || !strings.Contains(got[0].Error(), "서버 죽음") {
		t.Fatalf("OnError: %v", got)
	}
}

// 뿌리가 끝나지 않은 채 남은 span 도 Close 에서 나간다.
func TestCloseFlushesUnfinishedTrace(t *testing.T) {
	exp := &fakeExp{}
	tr := New(exp)
	ctx, _ := Start(tr.Attach(context.Background()), "graph", "graph")
	_, child := Start(ctx, "node", "a")
	child.End(nil)
	closeOK(t, tr)
	if len(exp.all()) != 1 {
		t.Fatalf("남은 span 이 나가야 함: %d", len(exp.all()))
	}
}

// 병렬 갈래처럼 여러 고루틴이 동시에 자식을 만든다. -race 로도 돌려 본다.
func TestConcurrentChildren(t *testing.T) {
	exp := &fakeExp{}
	tr := New(exp)
	ctx, root := Start(tr.Attach(context.Background()), "graph", "graph")
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, s := Start(ctx, "node", "n")
			s.SetMeta("k", "v")
			s.End(nil)
		}()
	}
	wg.Wait()
	root.End(nil)
	closeOK(t, tr)
	if len(exp.all()) != 51 {
		t.Fatalf("span %d개", len(exp.all()))
	}
}

type fakeLlm struct {
	resp llm.Response
	err  error
}

func (f fakeLlm) Chat(context.Context, []llm.Message) (llm.Response, error) { return f.resp, f.err }

func TestWrapLlmRecordsMetadataOnly(t *testing.T) {
	exp := &fakeExp{}
	tr := New(exp)
	ctx, root := Start(tr.Attach(context.Background()), "graph", "graph")
	ctx = WithPrompt(ctx, "tech")

	l := WrapLlm(fakeLlm{resp: llm.Response{Text: "비밀 답", Model: "m1", Usage: llm.Usage{InputTokens: 10, OutputTokens: 4}}})
	resp, err := l.Chat(ctx, []llm.Message{{Role: "user", Content: "이력서 본문 김하늘"}})
	if err != nil || resp.Text != "비밀 답" {
		t.Fatalf("원래 응답이 그대로 가야 함: %v %v", resp, err)
	}
	root.End(nil)
	closeOK(t, tr)

	var gen *Span
	for _, s := range exp.all() {
		if s.Kind == "generation" {
			gen = s
		}
	}
	if gen == nil || gen.Model != "m1" || !gen.HasUsage || gen.InputTokens != 10 || gen.OutputTokens != 4 || gen.PromptName != "tech" || gen.Name != "llm:tech" {
		t.Fatalf("generation: %+v", gen)
	}
	if gen.ParentID != root.SpanID {
		t.Errorf("부모가 지금 span 이어야 함")
	}
}

func TestWrapLlmAPIErrorKeepsStatusNotBody(t *testing.T) {
	exp := &fakeExp{}
	tr := New(exp)
	ctx, root := Start(tr.Attach(context.Background()), "graph", "graph")
	apiErr := &llm.APIError{StatusCode: 429, Body: "echo: 이력서 본문 김하늘"}
	_, err := WrapLlm(fakeLlm{err: apiErr}).Chat(ctx, nil)
	if !errors.Is(err, apiErr) {
		t.Fatalf("원래 에러가 그대로 가야 함: %v", err)
	}
	root.End(nil)
	closeOK(t, tr)
	for _, s := range exp.all() {
		if s.Kind == "generation" {
			if s.Err != "LLM 서버 오류: HTTP 429" || s.Meta["http_status"] != "429" || strings.Contains(s.Err, "김하늘") {
				t.Fatalf("Err=%q Meta=%v", s.Err, s.Meta)
			}
			return
		}
	}
	t.Fatal("generation 이 없음")
}

func TestWrapLlmWithoutTracerJustCalls(t *testing.T) {
	resp, err := WrapLlm(fakeLlm{resp: llm.Response{Text: "x"}}).Chat(context.Background(), nil)
	if err != nil || resp.Text != "x" {
		t.Fatalf("%v %v", resp, err)
	}
}

// 서버처럼 오래 도는 프로그램은 Close 를 안 부른다. 뿌리가 끝나면 스스로 나가야 한다.
func TestRootEndExportsWithoutClose(t *testing.T) {
	exp := &fakeExp{}
	tr := New(exp)
	ctx, root := Start(tr.Attach(context.Background()), "graph", "graph")
	_, child := Start(ctx, "node", "a")
	child.End(nil)
	root.End(nil)
	deadline := time.Now().Add(2 * time.Second)
	for len(exp.all()) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(exp.all()) != 2 {
		t.Fatalf("Close 없이도 뿌리가 끝나면 나가야 함: %d", len(exp.all()))
	}
}
