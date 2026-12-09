package screening

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"hrscreener/internal/llm"
)

// scripted 는 "tech-1", "hr-1" 처럼 번호가 붙은 답을 돌려주는 가짜 LLM 이다.
func scripted(rounds int) *router {
	q := map[string][]string{"실무 기술 리드": nil, "HR 담당관": nil}
	for i := 1; i <= rounds; i++ {
		q["실무 기술 리드"] = append(q["실무 기술 리드"], fmt.Sprintf(`{"score":4,"comment":"tech-%d","concerns":[]}`, i))
		q["HR 담당관"] = append(q["HR 담당관"], fmt.Sprintf(`{"score":3,"comment":"hr-%d","concerns":[]}`, i))
	}
	return newRouter(q)
}

func TestDebateRounds(t *testing.T) {
	for _, rounds := range []int{1, 2, 3} {
		t.Run(fmt.Sprintf("%d라운드", rounds), func(t *testing.T) {
			d, _, _ := newDeps(t, nil)
			d.Llm = scripted(rounds)
			d.DebateRounds = rounds
			got, err := d.DebateTeam(timeoutCtx(t), input())
			if err != nil {
				t.Fatal(err)
			}
			var want []string
			for i := 1; i <= rounds; i++ {
				want = append(want, fmt.Sprintf("tech-%d", i), fmt.Sprintf("hr-%d", i))
			}
			var gotLog []string
			for _, m := range got.DebateLog {
				gotLog = append(gotLog, m.Content)
			}
			if !slices.Equal(gotLog, want) {
				t.Fatalf("토론 순서: %v, 기대 %v", gotLog, want)
			}
			// 최종 의견은 각자의 마지막 발언이다.
			if got.TechReview["comment"] != fmt.Sprintf("tech-%d", rounds) || got.HRReview["comment"] != fmt.Sprintf("hr-%d", rounds) {
				t.Fatalf("최종 의견: %+v %+v", got.TechReview, got.HRReview)
			}
		})
	}
}

func TestDebateDefaultRounds(t *testing.T) {
	d, _, _ := newDeps(t, nil)
	d.Llm = scripted(defaultDebateRounds)
	got, err := d.DebateTeam(timeoutCtx(t), input())
	if err != nil || len(got.DebateLog) != 2*defaultDebateRounds {
		t.Fatalf("기본 라운드: %v %+v", err, got.DebateLog)
	}
}

// panicLlm 은 부르면 패닉을 내는 LLM 이다.
type panicLlm struct{}

func (panicLlm) Chat(ctx context.Context, msgs []llm.Message) (llm.Response, error) {
	panic("LLM 이 깨졌다")
}

func TestDebateAgentPanicBecomesError(t *testing.T) {
	d, _, _ := newDeps(t, nil)
	d.Llm = panicLlm{}
	_, err := d.DebateTeam(timeoutCtx(t), input())
	if err == nil || !strings.Contains(err.Error(), "패닉") {
		t.Fatalf("패닉이 에러로 바뀌어야 함(프로그램이 죽으면 안 됨): %v", err)
	}
}

func TestDebateFailureDoesNotHang(t *testing.T) {
	// HR 이 두 번째 발언을 못 해 실패해도 상대가 영원히 기다리지 않아야 한다.
	q := scripted(2)
	q.queues["HR 담당관"] = q.queues["HR 담당관"][:1]
	d, _, _ := newDeps(t, nil)
	d.Llm = q
	if _, err := d.DebateTeam(timeoutCtx(t), input()); err == nil || strings.Contains(err.Error(), "deadline") {
		t.Fatalf("멈추지 않고 에러로 끝나야 함: %v", err)
	}
}
