// [도메인] Package domain 은 접수와 공고처럼 이 서비스의 핵심 개념과, 그것을 저장하는 곳의 약속(Store)을 둔다.
// 다른 패키지를 가져오지 않는다. api, 저장소 구현, 시험이 모두 이 패키지를 바라본다.
package domain

import (
	"context"
	"time"
)

// Submission 은 접수 한 건의 기록이다. 조회 코드 원문은 없고 해시만 있다.
type Submission struct {
	ID         string
	CodeHash   string // 조회 코드의 SHA-256 (16진수)
	Role       string
	ResumeFile string // 업로드 폴더 안의 파일 이름
	JobID      string // 지원한 공고. 공고 없이 직무 이름만 적어 낸 접수는 ""
	CreatedAt  time.Time
}

// Job 은 채용 공고(JD)다. 접수 때 본문이 심사 상태에 복사되므로, 공고를 나중에 바꿔도 이미 낸 접수의 심사는 그대로다.
type Job struct {
	ID          string
	Title       string // 직무 이름. 접수의 직무(TargetRole)가 된다
	Description string // 공고 본문(요건, 우대사항 등)
	CreatedAt   time.Time
}

// Store 는 접수 기록과 중복 표를 저장하는 곳이다. 심사 진행 상태는 여기 없고 체크포인트에 있다.
type Store interface {
	// Owner 는 중복 키를 지금 쥐고 있는 접수 ID 를 돌려준다. 없으면 "".
	Owner(ctx context.Context, key string) (string, error)
	// Reserve 는 키가 비어 있거나 stale 접수가 쥐고 있으면 id 로 바꾸고 ""를 돌려준다.
	// 다른 접수가 쥐고 있으면 그 ID 를 돌려준다. 확인과 바꾸기는 한 번에 일어난다(동시에 들어와도 한 건만 성공).
	Reserve(ctx context.Context, key, id, stale string) (taken string, err error)
	// Release 는 id 가 쥐고 있는 키를 놓는다. (저장에 실패했을 때 되돌리는 용도)
	Release(ctx context.Context, key, id string) error
	Add(ctx context.Context, s Submission) error
	// Get 은 없으면 nil, nil.
	Get(ctx context.Context, id string) (*Submission, error)
	// List 는 최근 것부터 limit 건. jobID 가 ""가 아니면 그 공고에 낸 접수만.
	List(ctx context.Context, limit int, jobID string) ([]Submission, error)

	CreateJob(ctx context.Context, j Job) error
	// GetJob 은 없으면 nil, nil.
	GetJob(ctx context.Context, id string) (*Job, error)
	// ListJobs 는 최근 것부터 limit 건.
	ListJobs(ctx context.Context, limit int) ([]Job, error)
	// UpdateJob 은 제목과 본문을 바꾼다. 그런 공고가 없으면 false.
	UpdateJob(ctx context.Context, id, title, description string) (bool, error)
}
