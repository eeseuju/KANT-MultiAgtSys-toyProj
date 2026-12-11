package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

const schema = `
CREATE TABLE IF NOT EXISTS checkpoints (
	thread_id	TEXT		NOT NULL,
	step		INT			NOT NULL,
	node		TEXT		NOT NULL,
	next_node	TEXT,
	status		TEXT		NOT NULL,
	state		JSONB		NOT NULL,
	patch		JSONB,
	created_at	TIMESTAMPTZ NOT NULL DEFAULT now(),
	PRIMARY KEY (thread_id, step)
)`

// addPatchColumn 은 patch 열이 생기기 전에 만든 테이블에 patch 열을 더한다. 이미 있으면 아무 일도 하지 않는다.
const addPatchColumn = `ALTER TABLE checkpoints ADD COLUMN IF NOT EXISTS patch JSONB`

// [어댑터] PostgresSaver 는 체크포인트를 PostgreSQL 에 저장하는 Checkpointer
type PostgresSaver struct {
	db *sql.DB
}

var _ Checkpointer = (*PostgresSaver)(nil)

func NewPostgresSaver(db *sql.DB) *PostgresSaver { return &PostgresSaver{db: db} }

// Migrate 는 checkpoints 테이블이 없으면 만들고, 오래된 테이블에는 patch 열을 더한다. 여러 번 불러도 안전하다.
func (p *PostgresSaver) Migrate(ctx context.Context) error {
	for _, q := range []string{schema, addPatchColumn} {
		if _, err := p.db.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("checkpoints 테이블 준비 실패: %w", err)
		}
	}
	return nil
}

func (p *PostgresSaver) Save(ctx context.Context, cp Checkpoint) error {
	// next_node, patch 가 비어 있으면 NULL 로 저장한다.
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO checkpoints (thread_id, step, node, next_node, status, state, patch)
		VALUES ($1, $2, $3, NULLIF($4, ''), $5, $6::jsonb, NULLIF($7, '')::jsonb)`,
		cp.ThreadID, cp.Step, cp.Node, cp.NextNode, string(cp.Status), string(cp.State), string(cp.Patch))
	if err != nil {
		return fmt.Errorf("체크포인트 저장 실패 (thread %q, step %d): %w", cp.ThreadID, cp.Step, err)
	}
	return nil
}

const selectCols = `SELECT thread_id, step, node, COALESCE(next_node, ''), status, state, COALESCE(patch::text, '') FROM checkpoints`

type scanner interface{ Scan(dest ...any) error }

func scanCheckpoint(s scanner) (Checkpoint, error) {
	var cp Checkpoint
	var status, patch string
	var state []byte
	if err := s.Scan(&cp.ThreadID, &cp.Step, &cp.Node, &cp.NextNode, &status, &state, &patch); err != nil {
		return cp, err
	}
	cp.Status = Status(status)
	cp.State = state
	if patch != "" {
		cp.Patch = []byte(patch)
	}
	return cp, nil
}

func (p *PostgresSaver) LoadLatest(ctx context.Context, threadID string) (*Checkpoint, error) {
	row := p.db.QueryRowContext(ctx, selectCols+` WHERE thread_id = $1 ORDER BY step DESC LIMIT 1`, threadID)
	cp, err := scanCheckpoint(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("체크포인트 조회 실패 (thread %q): %w", threadID, err)
	}
	return &cp, nil
}

func (p *PostgresSaver) List(ctx context.Context, threadID string) ([]Checkpoint, error) {
	rows, err := p.db.QueryContext(ctx, selectCols+` WHERE thread_id = $1 ORDER BY step`, threadID)
	if err != nil {
		return nil, fmt.Errorf("체크포인트 목록 조회 실패 (thread %q): %w", threadID, err)
	}
	defer rows.Close()

	var out []Checkpoint
	for rows.Next() {
		cp, err := scanCheckpoint(rows)
		if err != nil {
			return nil, fmt.Errorf("체크포인트 읽기 실패 (thread %q): %w", threadID, err)
		}
		out = append(out, cp)
	}
	return out, rows.Err()
}
