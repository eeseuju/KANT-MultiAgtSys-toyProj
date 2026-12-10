// Package envfile 은 .env 파일의 KEY=VALUE 줄을 환경 변수로 올린다.
package envfile

import (
	"bufio"
	"errors"
	"io/fs"
	"log"
	"os"
	"strings"
)

// Load 는 path 의 값을 환경 변수로 올린다. 파일이 없으면 아무 일도 하지 않는다.
// 이미 정해진 환경 변수는 덮어쓰지 않는다(터미널에서 직접 준 값이 .env 보다 우선).
// shortcut: 따옴표 안의 줄바꿈, 변수 치환(${X}), 줄 끝 주석은 지원하지 않는다. 필요해지면 godotenv 를 쓴다.
func Load(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
		key, val = strings.TrimSpace(key), strings.TrimSpace(val)
		if !ok || key == "" {
			continue
		}
		if n := len(val); n >= 2 && (val[0] == '"' || val[0] == '\'') && val[n-1] == val[0] {
			val = val[1 : n-1]
		}
		if _, set := os.LookupEnv(key); !set {
			os.Setenv(key, val)
		}
	}
	return sc.Err()
}

// Must 는 Load 가 실패하면 프로그램을 끝낸다. main 첫머리에서 쓴다.
func Must(path string) {
	if err := Load(path); err != nil {
		log.Fatalf(".env 를 읽지 못했다: %v", err)
	}
}
