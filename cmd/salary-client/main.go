// salary-client: salary-mcp 서버에 연차와 희망 연봉(만원)을 보내 결과를 한 줄로 본다. (U10)
// 사용: go run ./cmd/salary-client 5 6500
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strconv"

	"hrscreener/internal/envfile"
	"hrscreener/internal/mcpclient"
)

func main() {
	envfile.Must(".env") // 있으면 .env 의 값을 쓴다(터미널에서 정한 값이 우선)
	if len(os.Args) != 3 {
		log.Fatal("사용법: salary-client <연차> <희망연봉(만원)>")
	}
	years, err1 := strconv.Atoi(os.Args[1])
	desired, err2 := strconv.Atoi(os.Args[2])
	if err1 != nil || err2 != nil {
		log.Fatal("연차와 희망 연봉은 정수여야 한다")
	}
	endpoint := os.Getenv("SALARY_MCP_URL")
	if endpoint == "" {
		endpoint = "http://127.0.0.1:8081/mcp"
	}
	verdict, err := mcpclient.NewSalary(endpoint).Check(context.Background(), years, desired)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(verdict)
}
