// salary-mcp: 연봉 밴드 확인 도구를 Streamable HTTP 로 제공하는 서버 (U10)
package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"hrscreener/internal/envfile"
	"hrscreener/internal/salarymcp"
)

func main() {
	envfile.Must(".env") // 있으면 .env 의 값을 쓴다(터미널에서 정한 값이 우선)
	addr := os.Getenv("SALARY_MCP_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8081" // 이 PC 안에서만 받는다. 인증이 없으므로 바깥에 열지 않는다.
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", salarymcp.NewHandler(salarymcp.NewServer()))

	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	log.Printf("salary-mcp 서버 시작: http://%s/mcp", addr)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}
