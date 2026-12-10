package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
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

// MemoryStore 는 메모리에만 저장한다. 프로그램을 끄면 사라진다.
type MemoryStore struct {
	mu       sync.Mutex
	keys     map[string]string
	subs     map[string]Submission
	order    []string
	jobs     map[string]Job
	jobOrder []string
}

var _ Store = (*MemoryStore)(nil)

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{keys: map[string]string{}, subs: map[string]Submission{}, jobs: map[string]Job{}}
}

func (m *MemoryStore) Owner(_ context.Context, key string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.keys[key], nil
}

func (m *MemoryStore) Reserve(_ context.Context, key, id, stale string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, ok := m.keys[key]; ok && cur != stale {
		return cur, nil
	}
	m.keys[key] = id
	return "", nil
}

func (m *MemoryStore) Release(_ context.Context, key, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.keys[key] == id {
		delete(m.keys, key)
	}
	return nil
}

func (m *MemoryStore) Add(_ context.Context, s Submission) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.subs[s.ID]; dup {
		return fmt.Errorf("접수 ID %q 가 이미 있다", s.ID)
	}
	m.subs[s.ID] = s
	m.order = append(m.order, s.ID)
	return nil
}

func (m *MemoryStore) Get(_ context.Context, id string) (*Submission, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.subs[id]
	if !ok {
		return nil, nil
	}
	return &s, nil
}

func (m *MemoryStore) List(_ context.Context, limit int, jobID string) ([]Submission, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Submission
	for i := len(m.order) - 1; i >= 0 && len(out) < limit; i-- {
		if s := m.subs[m.order[i]]; jobID == "" || s.JobID == jobID {
			out = append(out, s)
		}
	}
	return out, nil
}

func (m *MemoryStore) CreateJob(_ context.Context, j Job) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.jobs[j.ID]; dup {
		return fmt.Errorf("공고 ID %q 가 이미 있다", j.ID)
	}
	m.jobs[j.ID] = j
	m.jobOrder = append(m.jobOrder, j.ID)
	return nil
}

func (m *MemoryStore) GetJob(_ context.Context, id string) (*Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return nil, nil
	}
	return &j, nil
}

func (m *MemoryStore) UpdateJob(_ context.Context, id, title, description string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return false, nil
	}
	j.Title, j.Description = title, description
	m.jobs[id] = j
	return true, nil
}

func (m *MemoryStore) ListJobs(_ context.Context, limit int) ([]Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Job
	for i := len(m.jobOrder) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, m.jobs[m.jobOrder[i]])
	}
	return out, nil
}

const storeSchema = `
CREATE TABLE IF NOT EXISTS submissions (
	id          TEXT        PRIMARY KEY,
	code_hash   TEXT        NOT NULL,
	role        TEXT        NOT NULL,
	resume_file TEXT        NOT NULL,
	created_at  TIMESTAMPTZ NOT NULL
);
-- U13c 에서 만든 표에도 열을 더한다. 이미 있으면 아무 일도 하지 않는다.
ALTER TABLE submissions ADD COLUMN IF NOT EXISTS job_id TEXT NOT NULL DEFAULT '';
CREATE TABLE IF NOT EXISTS jobs (
	id          TEXT        PRIMARY KEY,
	title       TEXT        NOT NULL,
	description TEXT        NOT NULL,
	created_at  TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS jobs_created_at ON jobs (created_at DESC);
CREATE INDEX IF NOT EXISTS submissions_created_at ON submissions (created_at DESC);
CREATE TABLE IF NOT EXISTS dedupe_keys (
	key       TEXT PRIMARY KEY,
	thread_id TEXT NOT NULL
)`

// PostgresStore 는 접수 기록을 PostgreSQL 에 저장한다. 서버를 다시 켜도 남는다.
type PostgresStore struct{ db *sql.DB }

var _ Store = (*PostgresStore)(nil)

func NewPostgresStore(db *sql.DB) *PostgresStore { return &PostgresStore{db: db} }

// Migrate 는 표가 없으면 만든다. 여러 번 불러도 안전하다.
func (p *PostgresStore) Migrate(ctx context.Context) error {
	if _, err := p.db.ExecContext(ctx, storeSchema); err != nil {
		return fmt.Errorf("접수 표 준비 실패: %w", err)
	}
	return nil
}

func (p *PostgresStore) Owner(ctx context.Context, key string) (string, error) {
	var id string
	err := p.db.QueryRowContext(ctx, `SELECT thread_id FROM dedupe_keys WHERE key = $1`, key).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func (p *PostgresStore) Reserve(ctx context.Context, key, id, stale string) (string, error) {
	// 키가 없으면 넣고, 있으면 stale 이 쥐고 있을 때만 바꾼다. 아니면 아무 행도 돌아오지 않는다.
	var got string
	err := p.db.QueryRowContext(ctx, `
		INSERT INTO dedupe_keys (key, thread_id) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET thread_id = EXCLUDED.thread_id WHERE dedupe_keys.thread_id = $3
		RETURNING thread_id`, key, id, stale).Scan(&got)
	if err == nil {
		return "", nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	return p.Owner(ctx, key)
}

func (p *PostgresStore) Release(ctx context.Context, key, id string) error {
	_, err := p.db.ExecContext(ctx, `DELETE FROM dedupe_keys WHERE key = $1 AND thread_id = $2`, key, id)
	return err
}

func (p *PostgresStore) Add(ctx context.Context, s Submission) error {
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO submissions (id, code_hash, role, resume_file, created_at, job_id) VALUES ($1, $2, $3, $4, $5, $6)`,
		s.ID, s.CodeHash, s.Role, s.ResumeFile, s.CreatedAt, s.JobID)
	return err
}

func (p *PostgresStore) Get(ctx context.Context, id string) (*Submission, error) {
	var s Submission
	err := p.db.QueryRowContext(ctx,
		`SELECT id, code_hash, role, resume_file, created_at, job_id FROM submissions WHERE id = $1`, id).
		Scan(&s.ID, &s.CodeHash, &s.Role, &s.ResumeFile, &s.CreatedAt, &s.JobID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func (p *PostgresStore) List(ctx context.Context, limit int, jobID string) ([]Submission, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, code_hash, role, resume_file, created_at, job_id FROM submissions
		 WHERE $2 = '' OR job_id = $2 ORDER BY created_at DESC, id LIMIT $1`, limit, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Submission
	for rows.Next() {
		var s Submission
		if err := rows.Scan(&s.ID, &s.CodeHash, &s.Role, &s.ResumeFile, &s.CreatedAt, &s.JobID); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (p *PostgresStore) CreateJob(ctx context.Context, j Job) error {
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO jobs (id, title, description, created_at) VALUES ($1, $2, $3, $4)`,
		j.ID, j.Title, j.Description, j.CreatedAt)
	return err
}

func (p *PostgresStore) GetJob(ctx context.Context, id string) (*Job, error) {
	var j Job
	err := p.db.QueryRowContext(ctx,
		`SELECT id, title, description, created_at FROM jobs WHERE id = $1`, id).
		Scan(&j.ID, &j.Title, &j.Description, &j.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &j, nil
}

func (p *PostgresStore) UpdateJob(ctx context.Context, id, title, description string) (bool, error) {
	res, err := p.db.ExecContext(ctx, `UPDATE jobs SET title = $2, description = $3 WHERE id = $1`, id, title, description)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (p *PostgresStore) ListJobs(ctx context.Context, limit int) ([]Job, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, title, description, created_at FROM jobs ORDER BY created_at DESC, id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		var j Job
		if err := rows.Scan(&j.ID, &j.Title, &j.Description, &j.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}
