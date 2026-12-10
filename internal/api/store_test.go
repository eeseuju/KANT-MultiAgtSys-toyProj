package api

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"hrscreener/internal/domain"
)

// testStoreContract 는 Store 구현이면 누구나 지켜야 하는 약속을 확인한다. 메모리와 Postgres 가 같은 시험을 통과한다.
func testStoreContract(t *testing.T, st domain.Store) {
	ctx := context.Background()

	if got, err := st.Owner(ctx, "k1"); err != nil || got != "" {
		t.Fatalf("빈 키: %q %v", got, err)
	}
	if taken, err := st.Reserve(ctx, "k1", "A", ""); err != nil || taken != "" {
		t.Fatalf("빈 키 잡기: %q %v", taken, err)
	}
	if got, _ := st.Owner(ctx, "k1"); got != "A" {
		t.Fatalf("Owner = %q", got)
	}
	if taken, _ := st.Reserve(ctx, "k1", "B", ""); taken != "A" {
		t.Fatalf("이미 잡힌 키: taken = %q (A 여야 함)", taken)
	}
	if taken, _ := st.Reserve(ctx, "k1", "B", "엉뚱한ID"); taken != "A" {
		t.Fatalf("stale 이 다르면 못 바꾼다: taken = %q", taken)
	}
	if taken, _ := st.Reserve(ctx, "k1", "B", "A"); taken != "" {
		t.Fatalf("stale 이 맞으면 바꾼다: taken = %q", taken)
	}
	if got, _ := st.Owner(ctx, "k1"); got != "B" {
		t.Fatalf("바뀐 뒤 Owner = %q", got)
	}
	st.Release(ctx, "k1", "A") // 쥐고 있지 않은 쪽의 Release 는 아무 일도 안 한다
	if got, _ := st.Owner(ctx, "k1"); got != "B" {
		t.Fatalf("남의 키를 놓았다: %q", got)
	}
	st.Release(ctx, "k1", "B")
	if got, _ := st.Owner(ctx, "k1"); got != "" {
		t.Fatalf("놓은 뒤 Owner = %q", got)
	}

	// 동시에 같은 키를 잡으려 하면 한 쪽만 성공한다
	const n = 20
	wins := make(chan string, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			taken, err := st.Reserve(ctx, "race", fmt.Sprint("id", i), "")
			if err != nil {
				t.Error(err)
				return
			}
			if taken == "" {
				wins <- fmt.Sprint("id", i)
			}
		}()
	}
	wg.Wait()
	close(wins)
	if len(wins) != 1 {
		t.Fatalf("동시 Reserve 성공이 %d 건 (1건이어야 함)", len(wins))
	}

	// 접수 기록
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, id := range []string{"s1", "s2", "s3"} {
		err := st.Add(ctx, domain.Submission{ID: id, CodeHash: "h" + id, Role: "백엔드", ResumeFile: id + ".txt", CreatedAt: base.Add(time.Duration(i) * time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Add(ctx, domain.Submission{ID: "s1", CodeHash: "x", Role: "x", ResumeFile: "x", CreatedAt: base}); err == nil {
		t.Error("같은 ID 를 두 번 넣을 수 있다")
	}
	got, err := st.Get(ctx, "s2")
	if err != nil || got == nil || got.CodeHash != "hs2" || got.Role != "백엔드" || got.ResumeFile != "s2.txt" || !got.CreatedAt.Equal(base.Add(time.Minute)) {
		t.Fatalf("Get: %+v %v", got, err)
	}
	if got, err := st.Get(ctx, "없음"); got != nil || err != nil {
		t.Fatalf("없는 접수: %+v %v", got, err)
	}
	list, err := st.List(ctx, 2, "")
	if err != nil || len(list) != 2 || list[0].ID != "s3" || list[1].ID != "s2" {
		t.Fatalf("List(2) 는 최근 것부터 2건: %+v %v", list, err)
	}
}

func TestMemoryStoreContract(t *testing.T) { testStoreContract(t, NewMemoryStore()) }

// newPostgresStore 는 DATABASE_URL 이 있을 때만 쓸 수 있다. 시험 전용 schema 를 만들어 거기서만 일하고 끝나면 지운다.
func newPostgresStore(t *testing.T) (*PostgresStore, *sql.DB) {
	t.Helper()
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL 이 없어 Postgres 시험을 건너뜀")
	}
	admin, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	schema := "u13c_" + randHex(6)
	if _, err := admin.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Exec("DROP SCHEMA " + schema + " CASCADE") })

	sep := "?"
	if hasQuery(url) {
		sep = "&"
	}
	db, err := sql.Open("pgx", url+sep+"search_path="+schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ps := NewPostgresStore(db)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := ps.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := ps.Migrate(ctx); err != nil { // 두 번 불러도 안전
		t.Fatal(err)
	}
	return ps, db
}

func TestPostgresStoreContract(t *testing.T) {
	ps, _ := newPostgresStore(t)
	testStoreContract(t, ps)
}

func hasQuery(url string) bool {
	for _, c := range url {
		if c == '?' {
			return true
		}
	}
	return false
}

// testJobsContract 는 공고 저장 약속을 확인한다.
func testJobsContract(t *testing.T, st domain.Store) {
	ctx := context.Background()
	base := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	for i, id := range []string{"j1", "j2", "j3"} {
		err := st.CreateJob(ctx, domain.Job{ID: id, Title: "제목" + id, Description: "본문 " + id + "\n둘째 줄", CreatedAt: base.Add(time.Duration(i) * time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := st.CreateJob(ctx, domain.Job{ID: "j1", Title: "x", Description: "x", CreatedAt: base}); err == nil {
		t.Error("같은 공고 ID 를 두 번 넣을 수 있다")
	}
	got, err := st.GetJob(ctx, "j2")
	if err != nil || got == nil || got.Title != "제목j2" || got.Description != "본문 j2\n둘째 줄" || !got.CreatedAt.Equal(base.Add(time.Minute)) {
		t.Fatalf("GetJob: %+v %v", got, err)
	}
	if got, err := st.GetJob(ctx, "없음"); got != nil || err != nil {
		t.Fatalf("없는 공고: %+v %v", got, err)
	}
	list, err := st.ListJobs(ctx, 2)
	if err != nil || len(list) != 2 || list[0].ID != "j3" || list[1].ID != "j2" {
		t.Fatalf("ListJobs(2): %+v %v", list, err)
	}
	// 접수 기록의 공고 ID 도 저장된다
	sub := domain.Submission{ID: "withjob", CodeHash: "h", Role: "r", ResumeFile: "f", CreatedAt: base, JobID: "j2"}
	if err := st.Add(ctx, sub); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Get(ctx, "withjob"); got == nil || got.JobID != "j2" {
		t.Fatalf("JobID: %+v", got)
	}
	// 공고로 거른 목록
	if err := st.Add(ctx, domain.Submission{ID: "otherjob", CodeHash: "h", Role: "r", ResumeFile: "g", CreatedAt: base.Add(time.Hour), JobID: "j3"}); err != nil {
		t.Fatal(err)
	}
	if l, err := st.List(ctx, 10, "j2"); err != nil || len(l) != 1 || l[0].ID != "withjob" {
		t.Fatalf("List(j2): %+v %v", l, err)
	}
	if l, err := st.List(ctx, 10, "없는공고"); err != nil || len(l) != 0 {
		t.Fatalf("없는 공고로 거르면 빈 목록: %+v %v", l, err)
	}
	if l, _ := st.List(ctx, 10, ""); len(l) != 2 {
		t.Fatalf("거르지 않으면 전체: %+v", l)
	}
	// 수정
	if ok, err := st.UpdateJob(ctx, "j2", "새 제목", "새 본문"); err != nil || !ok {
		t.Fatalf("UpdateJob: %v %v", ok, err)
	}
	if got, _ := st.GetJob(ctx, "j2"); got == nil || got.Title != "새 제목" || got.Description != "새 본문" || !got.CreatedAt.Equal(base.Add(time.Minute)) {
		t.Fatalf("수정 뒤: %+v (등록 시각은 그대로여야 한다)", got)
	}
	if ok, err := st.UpdateJob(ctx, "없음", "x", "x"); err != nil || ok {
		t.Fatalf("없는 공고 수정: %v %v", ok, err)
	}
}

func TestMemoryJobsContract(t *testing.T) { testJobsContract(t, NewMemoryStore()) }

func TestPostgresJobsContract(t *testing.T) {
	ps, _ := newPostgresStore(t)
	testJobsContract(t, ps)
}

// U13c 에서 만든 표(job_id 열이 없는)에도 Migrate 가 열을 더해 준다.
func TestPostgresMigrateUpgradesOldSubmissionsTable(t *testing.T) {
	ps, db := newPostgresStore(t)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `DROP TABLE submissions; CREATE TABLE submissions (id TEXT PRIMARY KEY, code_hash TEXT NOT NULL, role TEXT NOT NULL, resume_file TEXT NOT NULL, created_at TIMESTAMPTZ NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO submissions VALUES ('old','h','r','f', now())`); err != nil {
		t.Fatal(err)
	}
	if err := ps.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := ps.Get(ctx, "old"); err != nil || got == nil || got.JobID != "" {
		t.Fatalf("옛 접수: %+v %v", got, err)
	}
}
