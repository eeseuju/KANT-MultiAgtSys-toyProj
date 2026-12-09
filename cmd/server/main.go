// server: 이력서 접수와 결과 조회 API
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
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"hrscreener/internal/api"
	"hrscreener/internal/engine"
	"hrscreener/internal/langfuse"
	"hrscreener/internal/llm"
	"hrscreener/internal/mcpclient"
	"hrscreener/internal/publish"
	"hrscreener/internal/screening"
	"hrscreener/internal/source"
	"hrscreener/internal/trace"
)

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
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
	} else {
		log.Print("DATABASE_URL 이 없어 체크포인트를 메모리에만 둔다 (재시작하면 사라진다)")
	}

	deps := screening.Deps{Publisher: publish.File{Dir: env("PUBLISH_DIR", "out")}}
	uploadDir := env("UPLOAD_DIR", "uploads")
	if err := os.MkdirAll(uploadDir, 0o700); err != nil {
		return err
	}
	deps.Source = source.Local{Root: uploadDir}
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

	g, err := screening.NewGraph(deps).Compile(saver)
	if err != nil {
		return err
	}
	a := api.New(api.Config{Graph: g, Saver: saver, UploadDir: uploadDir, Ctx: base})

	addr := env("SERVER_ADDR", "127.0.0.1:8080")
	srv := &http.Server{
		Addr:              addr,
		Handler:           a.Handler(),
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
