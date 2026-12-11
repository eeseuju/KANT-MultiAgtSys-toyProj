package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"

	"hrscreener/internal/domain"
)

// [어댑터] MemoryStore 는 메모리에만 저장한다. 프로그램을 끄면 사라진다.
type MemoryStore struct {
	mu       sync.Mutex
	keys     map[string]string
	subs     map[string]domain.Submission
	order    []string
	jobs     map[string]domain.Job
	jobOrder []string
}

var _ domain.Store = (*MemoryStore)(nil)

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{keys: map[string]string{}, subs: map[string]domain.Submission{}, jobs: map[string]domain.Job{}}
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

func (m *MemoryStore) Add(_ context.Context, s domain.Submission) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.subs[s.ID]; dup {
		return fmt.Errorf("접수 ID %q 가 이미 있다", s.ID)
	}
	m.subs[s.ID] = s
	m.order = append(m.order, s.ID)
	return nil
}

func (m *MemoryStore) Get(_ context.Context, id string) (*domain.Submission, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.subs[id]
	if !ok {
		return nil, nil
	}
	return &s, nil
}

func (m *MemoryStore) List(_ context.Context, limit int, jobID string) ([]domain.Submission, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.Submission
	for i := len(m.order) - 1; i >= 0 && len(out) < limit; i-- {
		if s := m.subs[m.order[i]]; jobID == "" || s.JobID == jobID {
			out = append(out, s)
		}
	}
	return out, nil
}

func (m *MemoryStore) CreateJob(_ context.Context, j domain.Job) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.jobs[j.ID]; dup {
		return fmt.Errorf("공고 ID %q 가 이미 있다", j.ID)
	}
	m.jobs[j.ID] = j
	m.jobOrder = append(m.jobOrder, j.ID)
	return nil
}

func (m *MemoryStore) GetJob(_ context.Context, id string) (*domain.Job, error) {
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

func (m *MemoryStore) ListJobs(_ context.Context, limit int) ([]domain.Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.Job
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
-- 예전에 만든 표에도 열을 더한다. 이미 있으면 아무 일도 하지 않는다.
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

// [어댑터] PostgresStore 는 접수 기록을 PostgreSQL 에 저장한다. 서버를 다시 켜도 남는다.
type PostgresStore struct{ db *sql.DB }

var _ domain.Store = (*PostgresStore)(nil)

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

func (p *PostgresStore) Add(ctx context.Context, s domain.Submission) error {
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO submissions (id, code_hash, role, resume_file, created_at, job_id) VALUES ($1, $2, $3, $4, $5, $6)`,
		s.ID, s.CodeHash, s.Role, s.ResumeFile, s.CreatedAt, s.JobID)
	return err
}

func (p *PostgresStore) Get(ctx context.Context, id string) (*domain.Submission, error) {
	var s domain.Submission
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

func (p *PostgresStore) List(ctx context.Context, limit int, jobID string) ([]domain.Submission, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, code_hash, role, resume_file, created_at, job_id FROM submissions
		 WHERE $2 = '' OR job_id = $2 ORDER BY created_at DESC, id LIMIT $1`, limit, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Submission
	for rows.Next() {
		var s domain.Submission
		if err := rows.Scan(&s.ID, &s.CodeHash, &s.Role, &s.ResumeFile, &s.CreatedAt, &s.JobID); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (p *PostgresStore) CreateJob(ctx context.Context, j domain.Job) error {
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO jobs (id, title, description, created_at) VALUES ($1, $2, $3, $4)`,
		j.ID, j.Title, j.Description, j.CreatedAt)
	return err
}

func (p *PostgresStore) GetJob(ctx context.Context, id string) (*domain.Job, error) {
	var j domain.Job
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

func (p *PostgresStore) ListJobs(ctx context.Context, limit int) ([]domain.Job, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, title, description, created_at FROM jobs ORDER BY created_at DESC, id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Job
	for rows.Next() {
		var j domain.Job
		if err := rows.Scan(&j.ID, &j.Title, &j.Description, &j.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}
