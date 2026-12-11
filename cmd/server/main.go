// [진입점] server: 이력서 접수와 결과 조회 API
// 필수 환경 변수: LLM_BASE_URL, LLM_API_KEY.
package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"hrscreener/internal/api"
	"hrscreener/internal/domain"
	"hrscreener/internal/engine"
	"hrscreener/internal/envfile"
	"hrscreener/internal/googleauth"
	"hrscreener/internal/langfuse"
	"hrscreener/internal/llm"
	"hrscreener/internal/mcpclient"
	"hrscreener/internal/notionauth"
	"hrscreener/internal/publish"
	"hrscreener/internal/screening"
	"hrscreener/internal/source"
	"hrscreener/internal/trace"
	"hrscreener/internal/web"
)

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	envfile.Must(".env") // 있으면 .env 의 값을 쓴다(터미널에서 정한 값이 우선)
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	base := context.Background() // 심사 실행의 바탕. 종료 신호로 바로 끊지 않고 마무리를 기다린다

	l, err := llm.NewHTTPFromEnv()
	if err != nil {
		return err
	}
	var model llm.Llm = l

	var saver engine.Checkpointer = engine.NewMemorySaver()
	var store domain.Store = api.NewMemoryStore()
	if url := os.Getenv("DATABASE_URL"); url != "" {
		db, err := sql.Open("pgx", url)
		if err != nil {
			return err
		}
		defer db.Close()
		ps := engine.NewPostgresSaver(db)
		if err := ps.Migrate(base); err != nil {
			return err
		}
		saver = ps
		pgStore := api.NewPostgresStore(db)
		if err := pgStore.Migrate(base); err != nil {
			return err
		}
		store = pgStore
	} else {
		log.Print("DATABASE_URL 이 없어 체크포인트와 접수 기록을 메모리에만 둔다 (재시작하면 사라진다)")
	}

	staff := os.Getenv("STAFF_TOKEN")
	switch {
	case staff == "":
		log.Print("STAFF_TOKEN 이 없어 담당자 API 를 끈다")
	case len(staff) < 16:
		return errors.New("STAFF_TOKEN 은 16자 이상이어야 한다 (예: openssl rand -hex 16)")
	}

	deps := screening.Deps{Publisher: publish.File{Dir: env("PUBLISH_DIR", "out")}}
	var drive api.DriveReader
	if os.Getenv("GOOGLE_CLIENT_ID") != "" { // 있으면 담당자가 Drive 파일을 이력서로 접수할 수 있다 (먼저 go run ./cmd/drive-login)
		h, err := googleauth.Handler(googleauth.DefaultPath)
		if err != nil {
			return err
		}
		d := &mcpclient.Drive{Endpoint: googleauth.Endpoint, Auth: h}
		if f := os.Getenv("GOOGLE_DRIVE_FOLDER_ID"); f != "" { // 고르기 화면을 이 폴더(하위 포함)로 좁힌다. 폴더 ID 또는 폴더 링크
			id, ok := api.DriveFileID(f)
			if !ok {
				return errors.New("GOOGLE_DRIVE_FOLDER_ID 는 폴더 ID 또는 폴더 링크여야 한다")
			}
			d.FolderID = id
		}
		drive = d
	}
	if ds := os.Getenv("NOTION_DATA_SOURCE_ID"); ds != "" { // 있으면 파일 대신 Notion 데이터베이스에 발행한다
		h, err := notionauth.Handler(notionauth.DefaultPath)
		if err != nil {
			return err
		}
		deps.Publisher = &mcpclient.Notion{Endpoint: notionauth.Endpoint, DataSourceID: ds, Auth: h}
	}
	notionDB := os.Getenv("NOTION_DB_URL")
	if notionDB != "" && !strings.HasPrefix(notionDB, "https://") { // 화면 링크가 되므로 javascript: 같은 것을 막는다
		return errors.New("NOTION_DB_URL 은 https:// 로 시작해야 합니다")
	}
	uploadDir := env("UPLOAD_DIR", "uploads")
	if err := os.MkdirAll(uploadDir, 0o700); err != nil {
		return err
	}
	if u := os.Getenv("SALARY_MCP_URL"); u != "" {
		deps.Salary = mcpclient.NewSalary(u)
	}

	var tr *trace.Tracer
	if os.Getenv("LANGFUSE_PUBLIC_KEY") != "" {
		lf, err := langfuse.NewFromEnv()
		if err != nil {
			return err
		}
		tr = trace.New(lf)
		model = trace.WrapLlm(model)
		deps.Prompts = &langfuse.Remote{Client: lf}
		base = tr.Attach(base)
	} else {
		log.Print("LANGFUSE 키가 없어 추적과 프롬프트 가져오기를 끈다 (내장 프롬프트 사용)")
	}
	deps.Llm = model
	// 글자가 없는 이미지 PDF 는 같은 LLM 에게 읽게 한다(LLM_MODEL 이 이미지를 지원해야 한다). 결과는 업로드 폴더에 .ocr.txt 로 남는다.
	deps.Source = source.Local{Root: uploadDir, OCR: source.NewLLMOCR(model)}

	g, err := screening.NewGraph(deps).Compile(saver)
	if err != nil {
		return err
	}
	a := api.New(api.Config{Graph: g, Saver: saver, UploadDir: uploadDir, Ctx: base, Store: store, StaffToken: staff, Drive: drive, NotionDBURL: notionDB})

	addr := env("SERVER_ADDR", "127.0.0.1:8080")
	srv := &http.Server{
		Addr:              addr,
		Handler:           web.Mount(a.Handler()), // /v1/ 은 API, 나머지는 화면
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second, // 업로드 시간 포함
		WriteTimeout:      15 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	sig, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-sig.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
	}()
	ln, err := net.Listen("tcp", addr) // 포트를 먼저 잡고, 잡힌 뒤에 시작을 알린다
	if err != nil {
		return err
	}
	log.Printf("server 시작: http://%s", ln.Addr())
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}

	// 종료: 진행 중인 심사와 추적 전송을 기다린다
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := a.Wait(ctx); err != nil {
		log.Printf("진행 중인 심사를 다 기다리지 못했다: %v", err)
	}
	if tr != nil {
		if err := tr.Close(ctx); err != nil {
			log.Printf("추적 전송 마무리 실패: %v", err)
		}
	}
	return nil
}
