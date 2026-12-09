package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // database/sql 에 "pgx" 드라이버를 등록한다
)

// testSaver 는 DATABASE_URL 이 있을 때만 Postgres 에 연결한다. 없으면 테스트를 건너뛴다.
func testSaver(t *testing.T) (*PostgresSaver, *sql.DB) {
	t.Helper()
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL 이 없어 Postgres 테스트를 건너뜀")
	}
	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatalf("DB 열기 실패: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("DB 연결 실패: %v", err)
	}
	saver := NewPostgresSaver(db)
	if err := saver.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return saver, db
}

// uniqueThread 는 테스트마다 겹치지 않는 thread ID 를 만들고, 끝나면 그 기록을 지운다.
func uniqueThread(t *testing.T, db *sql.DB) string {
	t.Helper()
	id := fmt.Sprintf("test-%s-%d", t.Name(), time.Now().UnixNano())
	t.Cleanup(func() { db.Exec(`DELETE FROM checkpoints WHERE thread_id = $1`, id) })
	return id
}

func TestPostgresSaveLoad(t *testing.T) {
	saver, db := testSaver(t)
	ctx := context.Background()
	id := uniqueThread(t, db)

	if none, err := saver.LoadLatest(ctx, id); err != nil || none != nil {
		t.Fatalf("기록이 없으면 nil, nil 이어야 한다: %v %+v", err, none)
	}

	first := Checkpoint{ThreadID: id, Step: 1, Node: "a", NextNode: "b", Status: StatusRunning, State: json.RawMessage(`{"n":1}`)}
	last := Checkpoint{ThreadID: id, Step: 2, Node: "b", NextNode: "", Status: StatusDone, State: json.RawMessage(`{"n":2}`)}
	for _, cp := range []Checkpoint{first, last} {
		if err := saver.Save(ctx, cp); err != nil {
			t.Fatal(err)
		}
	}

	got, err := saver.LoadLatest(ctx, id)
	if err != nil || got == nil || got.Step != 2 || got.NextNode != "" || got.Status != StatusDone {
		t.Fatalf("마지막 기록이 예상과 다름: %v %+v", err, got)
	}
	var s counter
	if err := json.Unmarshal(got.State, &s); err != nil || s.N != 2 {
		t.Fatalf("상태 복원 실패: %v %+v", err, s)
	}

	all, err := saver.List(ctx, id)
	if err != nil || len(all) != 2 || all[0].Step != 1 || all[0].NextNode != "b" || all[1].Step != 2 {
		t.Fatalf("목록이 예상과 다름: %v %+v", err, all)
	}

	if err := saver.Save(ctx, first); err == nil {
		t.Fatal("같은 (thread, step) 을 또 저장하면 에러여야 한다")
	}
}

func TestPostgresResumeAfterRestart(t *testing.T) {
	saver, db := testSaver(t)
	ctx := context.Background()
	id := uniqueThread(t, db)

	failures := 1
	if _, err := compile(t, flaky(&failures), saver).Invoke(ctx, id, counter{}); err == nil {
		t.Fatal("첫 실행은 실패해야 한다")
	}

	// 프로그램을 다시 켠 것처럼 DB 연결, 저장소, 그래프를 전부 새로 만든다.
	saver2 := NewPostgresSaver(db)
	got, err := compile(t, flaky(&failures), saver2).Resume(ctx, id)
	if err != nil {
		t.Fatalf("이어서 실행 실패: %v", err)
	}
	if got.N != 3 {
		t.Fatalf("결과가 예상과 다름: %+v", got)
	}

	cps, _ := saver2.List(ctx, id)
	wantStatus := []Status{StatusRunning, StatusFailed, StatusRunning, StatusDone}
	if len(cps) != 4 {
		t.Fatalf("체크포인트 개수: %d", len(cps))
	}
	for i, cp := range cps {
		if cp.Status != wantStatus[i] {
			t.Errorf("%d번째 status: %s", i, cp.Status)
		}
	}
}

func TestPostgresPatchRoundTrip(t *testing.T) {
	saver, db := testSaver(t)
	ctx := context.Background()
	id := uniqueThread(t, db)

	branch := Checkpoint{ThreadID: id, Step: 1, Node: "teams/a", NextNode: "teams", Status: StatusRunning,
		State: json.RawMessage(`{"n":0}`), Patch: json.RawMessage(`{"n":5}`)}
	plain := Checkpoint{ThreadID: id, Step: 2, Node: "teams", NextNode: "", Status: StatusDone, State: json.RawMessage(`{"n":5}`)}
	for _, cp := range []Checkpoint{branch, plain} {
		if err := saver.Save(ctx, cp); err != nil {
			t.Fatal(err)
		}
	}
	all, err := saver.List(ctx, id)
	if err != nil || len(all) != 2 {
		t.Fatalf("목록: %v %+v", err, all)
	}
	var p counter
	if err := json.Unmarshal(all[0].Patch, &p); err != nil || p.N != 5 {
		t.Fatalf("patch 복원: %v %s", err, all[0].Patch)
	}
	if all[1].Patch != nil {
		t.Fatalf("patch 가 없는 기록은 nil 이어야 한다: %s", all[1].Patch)
	}
}

func TestPostgresParallelResume(t *testing.T) {
	saver, db := testSaver(t)
	parallelResumeScenario(t, saver, uniqueThread(t, db))
}
