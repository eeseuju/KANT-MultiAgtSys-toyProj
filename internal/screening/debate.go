package screening

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"hrscreener/internal/engine"
)

// defaultDebateRounds 는 토론 라운드 수 기본값이다. 1 라운드 = 실무 리드 1번 + HR 담당관 1번 발언.
const defaultDebateRounds = 2

// turn 은 토론에서 한 번의 발언이다. Seq 는 전체 발언 순서(0, 1, 2, ...)다.
type turn struct {
	Seq     int
	Speaker string
	Review  map[string]any // comment, score, concerns
}

type agentResult struct {
	turns []turn
	err   error
}

// DebateTeam 은 실무 기술 리드와 HR 담당관이 서로 메시지를 주고받으며 평가하는 협업팀이다.
// 두 사람을 고루틴 둘로 돌리고, 발언은 채널로 주고받는다. (재심의 때는 이 팀만 다시 돈다.)
func (d Deps) DebateTeam(ctx context.Context, s CandidateScreeningState) (CandidateScreeningState, error) {
	rounds := d.DebateRounds
	if rounds <= 0 {
		rounds = defaultDebateRounds
	}
	text, err := d.Source.Read(ctx, s.ResumePath)
	if err != nil {
		return CandidateScreeningState{}, err
	}
	header := "지원 직무: " + s.TargetRole
	if s.JobDescription != "" {
		header += "\n\n채용 공고(JD):\n" + s.JobDescription
	}
	header += "\n\n이력서:\n" + text
	if s.ReviewFeedback != "" { // 재심의로 다시 도는 토론이면 지난 합의에서 남은 쟁점을 준다
		header += "\n\n이전 합의 시도에서 남은 쟁점(이번 토론에서 답하세요): " + s.ReviewFeedback
	}

	roleVars := map[string]string{"role": s.TargetRole}
	ctx, cancel := context.WithCancel(ctx) // 한 쪽이 실패하면 상대를 멈춘다
	defer cancel()

	techToHR := make(chan turn) // 실무 리드의 발언이 HR 담당관에게 간다
	hrToTech := make(chan turn)
	techDone := make(chan agentResult, 1)
	hrDone := make(chan agentResult, 1)

	go func() {
		res := d.runAgent(ctx, "tech", true, rounds, header, roleVars, hrToTech, techToHR)
		if res.err != nil {
			cancel()
		}
		techDone <- res
	}()
	go func() {
		res := d.runAgent(ctx, "hr", false, rounds, header, roleVars, techToHR, hrToTech)
		if res.err != nil {
			cancel()
		}
		hrDone <- res
	}()

	tech, hr := <-techDone, <-hrDone

	// 멈추라고 해서 생긴 취소보다 진짜 원인을 먼저 보고한다.
	for _, r := range []struct {
		who string
		res agentResult
	}{{"tech", tech}, {"hr", hr}} {
		if r.res.err != nil && !errors.Is(r.res.err, context.Canceled) {
			return CandidateScreeningState{}, fmt.Errorf("%s: %w", r.who, r.res.err)
		}
	}
	if err := errors.Join(tech.err, hr.err); err != nil {
		return CandidateScreeningState{}, err
	}

	all := append(append([]turn(nil), tech.turns...), hr.turns...)
	sort.Slice(all, func(i, j int) bool { return all[i].Seq < all[j].Seq })
	log := make([]Message, len(all))
	for i, t := range all {
		log[i] = Message{Speaker: t.Speaker, Content: fmt.Sprint(t.Review["comment"])}
	}
	return CandidateScreeningState{
		TechReview: tech.turns[len(tech.turns)-1].Review, // 각자의 마지막 발언이 최종 의견이다
		HRReview:   hr.turns[len(hr.turns)-1].Review,
		DebateLog:  log,
	}, nil
}

// runAgent 는 토론 참가자 한 명이다. first 가 true 면 먼저 말한다.
// 번갈아 말하므로 first 쪽은 round 번 말하고 round-1 번 듣고, 다른 쪽은 round 번 듣고 마지막 발언은 보내지 않는다.
func (d Deps) runAgent(ctx context.Context, speaker string, first bool, rounds int, header string, vars map[string]string, in <-chan turn, out chan<- turn) (res agentResult) {
	defer func() {
		if r := recover(); r != nil { // 고루틴 안의 패닉은 프로그램 전체를 죽이므로 에러로 바꾼다
			res = agentResult{err: fmt.Errorf("패닉: %v", r)}
		}
	}()

	offset := 0
	if !first {
		offset = 1
	}
	var seen []turn // 지금까지 들은 것과 내가 한 말, 순서대로
	for i := 0; i < rounds; i++ {
		if !first || i > 0 {
			select {
			case t := <-in:
				seen = append(seen, t)
			case <-ctx.Done():
				return agentResult{err: ctx.Err()}
			}
		}
		var review map[string]any
		if err := d.askJSON(ctx, speaker, vars, header+transcript(seen), &review); err != nil {
			return agentResult{err: err}
		}
		t := turn{Seq: 2*i + offset, Speaker: speaker, Review: review}
		res.turns = append(res.turns, t)
		seen = append(seen, t)

		if first || i < rounds-1 { // 상대가 더 이상 듣지 않는 마지막 발언은 보내지 않는다
			select {
			case out <- t:
			case <-ctx.Done():
				return agentResult{err: ctx.Err()}
			}
		}
	}
	return res
}

// transcript 는 지금까지의 토론을 질문 뒤에 붙일 글로 만든다.
func transcript(seen []turn) string {
	if len(seen) == 0 {
		return "\n\n지금까지의 토론: (없음, 당신이 먼저 말합니다)"
	}
	var b strings.Builder
	b.WriteString("\n\n지금까지의 토론:\n")
	for _, t := range seen {
		fmt.Fprintf(&b, "- %s (점수 %v): %v\n", t.Speaker, t.Review["score"], t.Review["comment"])
	}
	return b.String()
}

var _ engine.Node[CandidateScreeningState] = Deps{}.DebateTeam
