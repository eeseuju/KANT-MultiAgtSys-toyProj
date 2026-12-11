// [진입점] Package web 은 담당자 화면(정적 파일)을 서버에 실어 준다. 화면은 브라우저에서 /v1 API 를 불러 그린다.
package web

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed static
var files embed.FS

// Mount 는 /v1/ 아래는 api 로, 나머지는 화면 파일로 보낸다.
func Mount(api http.Handler) http.Handler {
	sub, err := fs.Sub(files, "static")
	if err != nil {
		panic(err) // 내장 폴더 이름이 틀린 것뿐이다. 실행 전에 드러난다
	}
	static := http.FileServer(http.FS(sub))
	mux := http.NewServeMux()
	mux.Handle("/v1/", api)
	mux.Handle("/", secure(static))
	return mux
}

// secure 는 화면 응답에 보안 헤더를 붙인다. 스크립트는 같은 출처 파일만 허용한다(인라인 스크립트 금지).
func secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}
