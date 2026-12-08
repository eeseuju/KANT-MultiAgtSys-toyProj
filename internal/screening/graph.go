package screening

import "hrscreener/internal/engine"

// 노드 이름들.
const (
	NodeSupervisor = "main_supervisor"
	NodeCollect    = "collect_resume"
	NodeTech       = "tech_review"
	NodeHR         = "hr_review"
	NodeConsensus  = "consensus"
	NodePublish    = "publish_notion"
)

// 그래프를 만든다.
//	main_supervisor → collect_resume → tech_review → hr_review → consensus → publish_notion → END
func NewGraph(d Deps) *engine.Graph[CandidateScreeningState] {
	g := engine.NewGraph[CandidateScreeningState]()
	g.AddNode(NodeSupervisor, MainSupervisor)
	g.AddNode(NodeCollect, d.CollectResume)
	g.AddNode(NodeTech, d.TechReview)
	g.AddNode(NodeHR, d.HRReview)
	g.AddNode(NodeConsensus, d.Consensus)
	g.AddNode(NodePublish, d.PublishNotion)

	g.AddEdge(NodeSupervisor, NodeCollect)
	g.AddEdge(NodeCollect, NodeTech)
	g.AddEdge(NodeTech, NodeHR)
	g.AddEdge(NodeHR, NodeConsensus)
	g.AddEdge(NodeConsensus, NodePublish)
	g.AddEdge(NodePublish, engine.End)

	g.SetEntry(NodeSupervisor)
	g.SetMerge(Merge)
	return g
}
