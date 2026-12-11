package engine

import (
	"context"
	"encoding/json"
	"sync"
)

// Status 는 체크포인트 시점의 실행 상태.
type Status string

const (
	StatusRunning Status = "running"
	StatusDone    Status = "done"
	StatusFailed  Status = "failed"
)

// Checkpoint 는 노드 하나가 끝날 때마다 남기는 기록.
type Checkpoint struct {
	ThreadID string          `json:"thread_id"`
	Step     int             `json:"step"`
	Node     string          `json:"node"`      // 방금 실행한 노드
	NextNode string          `json:"next_node"` // 다음에 실행할 노드. 빈 문자열이면 끝
	Status   Status          `json:"status"`
	State    json.RawMessage `json:"state"` // 그 시점 상태를 JSON 으로 저장한 것
	Patch    json.RawMessage `json:"patch,omitempty"`
}

// Checkpointer 는 체크포인트를 저장하고 읽는 약속(인터페이스).
type Checkpointer interface {
	Save(ctx context.Context, cp Checkpoint) error
	// LoadLatest 는 가장 마지막 기록을 돌려준다. 기록이 없으면 nil, nil.
	LoadLatest(ctx context.Context, threadID string) (*Checkpoint, error)
	// List 는 한 실행(thread)의 기록을 저장된 순서대로 돌려준다.
	List(ctx context.Context, threadID string) ([]Checkpoint, error)
}

// [어댑터] MemorySaver 는 메모리에만 저장하는 Checkpointer. 프로그램이 끝나면 사라진다.
type MemorySaver struct {
	mu    sync.Mutex
	items []Checkpoint
}

// MemorySaver 가 Checkpointer 의 모든 메서드를 갖췄는지 컴파일 때 확인한다.
var _ Checkpointer = (*MemorySaver)(nil)

func NewMemorySaver() *MemorySaver { return &MemorySaver{} }

func (m *MemorySaver) Save(ctx context.Context, cp Checkpoint) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.items = append(m.items, cp)
	return nil
}

func (m *MemorySaver) LoadLatest(ctx context.Context, threadID string) (*Checkpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.items) - 1; i >= 0; i-- {
		if m.items[i].ThreadID == threadID {
			cp := m.items[i]
			return &cp, nil
		}
	}
	return nil, nil
}

func (m *MemorySaver) List(ctx context.Context, threadID string) ([]Checkpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Checkpoint
	for _, cp := range m.items {
		if cp.ThreadID == threadID {
			out = append(out, cp)
		}
	}
	return out, nil
}
