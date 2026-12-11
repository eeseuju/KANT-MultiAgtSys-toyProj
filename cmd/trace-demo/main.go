// [진입점] trace-demo 는 가짜 LLM 으로 심사 그래프를 한 번 돌리고, 그 추적을 Langfuse 로 보낸다.
// LLM 쿼터를 쓰지 않고 추적 화면을 확인하는 용도다.
// 실행: go run ./cmd/trace-demo   (LANGFUSE_HOST, LANGFUSE_PUBLIC_KEY, LANGFUSE_SECRET_KEY 가 환경에 있어야 한다)
//
//	SALARY_MCP_URL 이 있으면 연봉 MCP 도 실제로 부른다(도구 span 이 생긴다).
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"hrscreener/internal/engine"
	"hrscreener/internal/envfile"
	"hrscreener/internal/langfuse"
	"hrscreener/internal/llm"
	"hrscreener/internal/mcpclient"
	"hrscreener/internal/publish"
	"hrscreener/internal/screening"
	"hrscreener/internal/source"
	"hrscreener/internal/trace"
)

// canned 는 시스템 프롬프트의 첫머리(역할)에 따라 준비한 답을 순서대로 돌려준다.
type canned struct {
	mu      sync.Mutex
	replies map[string][]string
}

func (c *canned) Chat(_ context.Context, msgs []llm.Message) (llm.Response, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for start, q := range c.replies {
		if strings.HasPrefix(msgs[0].Content, start) && len(q) > 0 {
			c.replies[start] = q[1:]
			time.Sleep(150 * time.Millisecond) // 화면에서 시간이 보이도록
			return llm.Response{Text: q[0], Model: "demo-model", Usage: llm.Usage{InputTokens: 120, OutputTokens: 40}}, nil
		}
	}
	return llm.Response{}, fmt.Errorf("준비된 답이 없다: %.20s", msgs[0].Content)
}

func main() {
	envfile.Must(".env") // 있으면 .env 의 값을 쓴다(터미널에서 정한 값이 우선)
	lf, err := langfuse.NewFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	var salary screening.SalaryChecker = screening.NoSalaryChecker{}
	if u := os.Getenv("SALARY_MCP_URL"); u != "" {
		salary = mcpclient.NewSalary(u)
	}
	fake := &canned{replies: map[string][]string{
		"당신은 채용 서류 검증 담당자": {`{"name":"김하늘","years_of_exp":5,"desired_salary_man_won":6500,"education":"학사","job_changes":2,"skills":["Go"]}`},
		"당신은 실무 기술 리드":     {`{"score":4,"comment":"Go 운영 경험이 탄탄함","concerns":[]}`, `{"score":4,"comment":"연봉은 협의 가능","concerns":[]}`},
		"당신은 HR 담당관":       {`{"score":2,"comment":"희망 연봉이 높음","concerns":["연봉"]}`, `{"score":3,"comment":"조건부로 가능","concerns":["연봉"]}`},
		"당신은 심사 합의 담당자":    {`{"is_consensus":true,"final_decision":"조건부합격","conflict_reasons":["희망 연봉 초과"],"interview_questions":["q1","q2","q3"]}`},
	}}
	d := screening.Deps{
		Llm:       trace.WrapLlm(fake),
		Source:    source.Local{Root: "testdata/resumes"},
		Publisher: publish.File{Dir: filepath.Join(os.TempDir(), "hr-trace-demo")},
		Salary:    salary,
	}
	g, err := screening.NewGraph(d).Compile(engine.NewMemorySaver())
	if err != nil {
		log.Fatal(err)
	}

	tr := trace.New(lf)
	threadID := fmt.Sprintf("demo-%d", time.Now().Unix())
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := g.Invoke(tr.Attach(ctx), threadID, screening.CandidateScreeningState{ThreadID: threadID, ResumePath: "sample.txt", TargetRole: "백엔드 개발자"})
	if err != nil {
		log.Printf("심사 실패(추적에는 실패로 남는다): %v", err)
	} else {
		fmt.Printf("심사 완료: %s\n", out.FinalDecision)
	}
	// 프로그램이 끝나기 전에 내보내기를 기다린다
	closeCtx, closeCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer closeCancel()
	if err := tr.Close(closeCtx); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("추적을 보냈다. Langfuse 화면에서 세션 %q 를 찾는다.\n", threadID)
}
