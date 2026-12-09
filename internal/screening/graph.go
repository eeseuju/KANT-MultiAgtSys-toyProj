package screening

import "hrscreener/internal/engine"

// 노드 이름들.
const (
	NodeSupervisor = "main_supervisor"
	NodeVerify     = "verify_team"
	NodeDebate     = "debate_team"
	NodeTeams      = "teams"
	NodeRetry      = "debate_retry"
	NodeConsensus  = "consensus"
	NodePublish    = "publish_notion"
)

// NewGraph 는 심사 그래프를 만든다.
// verify_team(서브그래프)과 debate_team(토론)은 서로 기다리지 않고 동시에 실행된다. (teams 로 묶임)
// 합의에 실패하면 main_supervisor 로 되돌아가 토론팀(debate_retry)만 다시 돈다.
//
//	main_supervisor → teams[ verify_team ∥ debate_team ] → consensus ─ 합의 or 한도 ─→ publish_notion → END
//	      ↑                                                    │
//	      └── (재심의) main_supervisor → debate_retry → consensus ←┘
func NewGraph(d Deps) *engine.Graph[CandidateScreeningState] {
	if d.Salary == nil {
		d.Salary = NoSalaryChecker{}
	}
	g := engine.NewGraph[CandidateScreeningState]()
	g.AddNode(NodeSupervisor, MainSupervisor)
	engine.AddSubgraph(g, NodeVerify, d.verifyGraph(), verifyToInner, verifyToPatch)
	g.AddNode(NodeDebate, d.DebateTeam)
	engine.AddParallel(g, NodeTeams, NodeVerify, NodeDebate)
	g.AddNode(NodeRetry, d.DebateTeam) // 같은 함수를 다른 이름으로 한 번 더 등록한다
	g.AddNode(NodeConsensus, d.Consensus)
	g.AddNode(NodePublish, d.PublishNotion)

	g.AddConditionalEdges(NodeSupervisor, afterSupervisor)
	g.AddEdge(NodeTeams, NodeConsensus)
	g.AddEdge(NodeRetry, NodeConsensus)
	g.AddConditionalEdges(NodeConsensus, afterConsensus)
	g.AddEdge(NodePublish, engine.End)

	g.SetEntry(NodeSupervisor)
	g.SetMerge(Merge)
	return g
}
