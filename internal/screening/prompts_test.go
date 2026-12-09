package screening

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"hrscreener/internal/engine"
	"hrscreener/internal/langfuse"
	"hrscreener/internal/llm"
	"hrscreener/prompts"
)

// recorder 는 LLM 에 간 시스템 프롬프트를 기록한다. 서브팀과 토론팀이 동시에 부르므로 잠근다.
type recorder struct {
	llm.Llm
	mu      sync.Mutex
	systems []string
}

func (r *recorder) Chat(ctx context.Context, msgs []llm.Message) (llm.Response, error) {
	r.mu.Lock()
	r.systems = append(r.systems, msgs[0].Content)
	r.mu.Unlock()
	return r.Llm.Chat(ctx, msgs)
}

// find 는 prefix 로 시작하는 시스템 프롬프트 중 첫 번째를 돌려준다.
func (r *recorder) find(prefix string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.systems {
		if strings.HasPrefix(s, prefix) {
			return s
		}
	}
	return ""
}

// fakeLangfuse 는 tech 만 수정본을 주고, 나머지는 내장 프롬프트를 그대로 준다.
func fakeLangfuse(t *testing.T, techText string) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/api/public/v2/prompts/")
		text, err := prompts.Get(name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if name == "tech" {
			text = techText
		}
		json.NewEncoder(w).Encode(map[string]any{"name": name, "version": 7, "type": "text", "prompt": text, "labels": []string{"production"}})
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestGraphUsesLangfusePromptsAndBindsRole(t *testing.T) {
	ts := fakeLangfuse(t, "당신은 실무 기술 리드입니다. [원격판] {{role}} 직무를 평가합니다. JSON 하나로만 답하세요.")
	d, _, _ := newDeps(t, fullQueues())
	rec := &recorder{Llm: d.Llm}
	d.Llm = rec
	d.Prompts = &langfuse.Remote{Client: langfuse.New(ts.URL, "pk", "sk")}

	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	if _, err := c.Invoke(timeoutCtx(t), "t1", input()); err != nil {
		t.Fatal(err)
	}
	tech := rec.find("당신은 실무 기술 리드")
	if !strings.Contains(tech, "[원격판] 백엔드 개발자 직무") {
		t.Errorf("Langfuse 수정본과 직무가 들어가야 함: %q", tech)
	}
	for _, p := range []string{"당신은 실무 기술 리드", "당신은 HR 담당관", "당신은 심사 합의 담당자"} {
		s := rec.find(p)
		if s == "" || strings.Contains(s, "{{") || !strings.Contains(s, "백엔드 개발자") {
			t.Errorf("%s: 변수가 남았거나 직무가 없음: %q", p, s)
		}
	}
}

func TestGraphFallsBackWhenLangfuseDown(t *testing.T) {
	ts := fakeLangfuse(t, "")
	url := ts.URL
	ts.Close()
	d, _, _ := newDeps(t, fullQueues())
	fallbacks := map[string]bool{}
	var mu sync.Mutex
	d.Prompts = &langfuse.Remote{Client: langfuse.New(url, "pk", "sk"), OnFallback: func(name string, _ error) {
		mu.Lock()
		fallbacks[name] = true
		mu.Unlock()
	}}
	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	if _, err := c.Invoke(timeoutCtx(t), "t1", input()); err != nil {
		t.Fatalf("Langfuse 가 죽어도 내장 프롬프트로 끝나야 함: %v", err)
	}
	for _, n := range []string{"facts", "tech", "hr", "consensus"} {
		if !fallbacks[n] {
			t.Errorf("%s 의 대체가 알려지지 않음: %v", n, fallbacks)
		}
	}
}

// Langfuse 에서 프롬프트를 고치다가 값을 안 주는 변수를 넣으면, 조용히 넘어가지 않고 이름과 함께 실패한다.
func TestGraphUnknownPromptVariableFails(t *testing.T) {
	ts := fakeLangfuse(t, "당신은 실무 기술 리드입니다. {{salary}} 를 보세요.")
	d, _, _ := newDeps(t, fullQueues())
	d.Prompts = &langfuse.Remote{Client: langfuse.New(ts.URL, "pk", "sk")}
	c, _ := NewGraph(d).Compile(engine.NewMemorySaver())
	_, err := c.Invoke(timeoutCtx(t), "t1", input())
	if err == nil || !strings.Contains(err.Error(), "값이 없는 프롬프트 변수: salary") {
		t.Fatalf("err = %v", err)
	}
}
