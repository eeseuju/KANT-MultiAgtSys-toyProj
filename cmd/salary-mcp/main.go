// salary-mcp: 연봉 밴드 확인 도구를 Streamable HTTP 로 제공하는 서버 (U10)
package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"hrscreener/internal/salarymcp"
)

func main() {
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
