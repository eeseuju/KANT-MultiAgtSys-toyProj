package screening

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"hrscreener/internal/engine"
	"hrscreener/internal/langfuse"
	"hrscreener/internal/mcpclient"
	"hrscreener/internal/salarymcp"
	"hrscreener/internal/trace"
)

type spanSink struct {
	mu    sync.Mutex
	spans []*trace.Span
}

func (s *spanSink) Export(_ context.Context, spans []*trace.Span) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.spans = append(s.spans, spans...)
	return nil
}

func closeTracer(t *testing.T, tr *trace.Tracer) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := tr.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestFullGraphTrace(t *testing.T) {
	ts := httptest.NewServer(salarymcp.NewHandler(salarymcp.NewServer()))
	defer ts.Close()
	d, _, _ := newDeps(t, fullQueues())
	d.Llm = trace.WrapLlm(d.Llm)
	d.Salary = mcpclient.NewSalary(ts.URL)

	sink := &spanSink{}
	tr := trace.New(sink)
	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	if _, err := c.Invoke(tr.Attach(context.Background()), "접수-1", input()); err != nil {
		t.Fatal(err)
	}
	closeTracer(t, tr)

	byName := map[string][]*trace.Span{}
	traceIDs := map[string]bool{}
	byID := map[string]*trace.Span{}
	for _, s := range sink.spans {
		byName[s.Name] = append(byName[s.Name], s)
		traceIDs[s.TraceID] = true
		byID[s.SpanID] = s
		if s.Err != "" {
			t.Errorf("성공한 실행에 실패 기록: %s %q", s.Name, s.Err)
		}
		if s.Session != "접수-1" {
			t.Errorf("%s 의 session = %q", s.Name, s.Session)
		}
	}
	if len(traceIDs) != 1 {
		t.Fatalf("트레이스가 하나여야 함: %d", len(traceIDs))
	}
	for _, name := range []string{"graph", "main_supervisor", "teams", "verify_team", "debate_team", "extract_facts", "check_salary", "consensus", "publish_notion",
		"llm:facts", "llm:tech", "llm:hr", "llm:consensus", "check_salary_band"} {
		if len(byName[name]) == 0 {
			t.Errorf("%q span 이 없다. 있는 것: %v", name, keys(byName))
		}
	}
	// 토론은 라운드마다 부르므로 tech, hr 가 각각 2번
	if len(byName["llm:tech"]) != 2 || len(byName["llm:hr"]) != 2 {
		t.Errorf("토론 LLM 호출 수: tech %d, hr %d", len(byName["llm:tech"]), len(byName["llm:hr"]))
	}
	// 부모 관계: 도구 호출은 서류 검증 서브그래프 안, LLM 은 각 노드 안
	if g := byName["llm:tech"][0]; byID[g.ParentID] == nil || byID[g.ParentID].Name != "debate_team" || g.Model != "router" || !g.HasUsage || g.PromptName != "tech" {
		t.Errorf("tech generation: %+v", g)
	}
	if tool := byName["check_salary_band"][0]; tool.Kind != "tool" || byID[tool.ParentID] == nil {
		t.Errorf("tool span: %+v", tool)
	}
	if root := byName["graph"][0]; root.ParentID != "" {
		t.Errorf("뿌리 graph 의 부모가 있음")
	}
}

func keys(m map[string][]*trace.Span) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// 노드가 실패하면 그 노드와 위의 graph 가 실패로 기록되고, 이력서 내용은 어디에도 나가지 않는다.
func TestFailedRunIsTracedAndSendsNoResumeContent(t *testing.T) {
	var body string
	lf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		io.WriteString(w, `{}`)
	}))
	defer lf.Close()

	d, _, _ := newDeps(t, map[string][]string{"서류 검증 담당자": {factsReply}, "실무 기술 리드": techReplies}) // HR 답이 없어 실패
	d.Llm = trace.WrapLlm(d.Llm)
	tr := trace.New(langfuse.New(lf.URL, "pk", "sk"))
	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	if _, err := c.Invoke(tr.Attach(context.Background()), "접수-2", input()); err == nil {
		t.Fatal("실패해야 함")
	}
	closeTracer(t, tr)

	if body == "" {
		t.Fatal("추적이 전송되지 않음")
	}
	if !strings.Contains(body, `"stringValue":"ERROR"`) {
		t.Errorf("실패가 ERROR 로 기록돼야 함")
	}
	// sample.txt 의 이름, 경력 내용, 판정 문구, LLM 답이 전송 본문에 없어야 한다
	for _, secret := range []string{"김하늘", "가나다소프트", "라마바테크", "주문 API", "6,500", "Go 서비스 운영", "연봉은 협의 가능"} {
		if strings.Contains(body, secret) {
			t.Errorf("전송 본문에 개인정보/LLM 내용이 있음: %q", secret)
		}
	}
}
