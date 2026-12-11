// [진입점] echo-mcp: echo 도구 하나를 Streamable HTTP 로 제공하는 서버 (작은 시험)
package main

import (
	"log"
	"net/http"

	"hrscreener/internal/echomcp"
)

func main() {
	mux := http.NewServeMux()
	mux.Handle("/mcp", echomcp.NewHandler(echomcp.NewServer()))

	addr := "127.0.0.1:8080"
	log.Printf("echo-mcp 서버 시작: http://%s/mcp", addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatal(err)
	}
}
