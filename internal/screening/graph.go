package screening

import "hrscreener/internal/engine"

// 노드 이름들.
const (
	NodeSupervisor = "main_supervisor"
	NodeVerify     = "verify_team"
	NodeDebate     = "debate_team"
	NodeTeams      = "teams"
	NodeConsensus  = "consensus"
	NodePublish    = "publish_notion"
)

// NewGraph 는 심사 그래프를 만든다.
// verify_team(서브그래프)과 debate_team(토론)은 서로 기다리지 않고 동시에 실행된다. (teams 로 묶임)
//
//	main_supervisor → teams[ verify_team ∥ debate_team ] → consensus → publish_notion → END
func NewGraph(d Deps) *engine.Graph[CandidateScreeningState] {
	if d.Salary == nil {
		d.Salary = NoSalaryChecker{}
	}
	g := engine.NewGraph[CandidateScreeningState]()
	g.AddNode(NodeSupervisor, MainSupervisor)
	engine.AddSubgraph(g, NodeVerify, d.verifyGraph(), verifyToInner, verifyToPatch)
	g.AddNode(NodeDebate, d.DebateTeam)
	engine.AddParallel(g, NodeTeams, NodeVerify, NodeDebate)
	g.AddNode(NodeConsensus, d.Consensus)
	g.AddNode(NodePublish, d.PublishNotion)

	g.AddEdge(NodeSupervisor, NodeTeams)
	g.AddEdge(NodeTeams, NodeConsensus)
	g.AddEdge(NodeConsensus, NodePublish)
	g.AddEdge(NodePublish, engine.End)

	g.SetEntry(NodeSupervisor)
	g.SetMerge(Merge)
	return g
}
