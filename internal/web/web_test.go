package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMount(t *testing.T) {
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("api:" + r.URL.Path)) })
	h := Mount(api)
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}

	if rec := get("/v1/jobs"); rec.Body.String() != "api:/v1/jobs" {
		t.Errorf("/v1/ 은 api 로 가야 한다: %q", rec.Body)
	}
	rec := get("/")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "<title>서류 심사</title>") {
		t.Fatalf("/: %d %.80s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'self'") || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("보안 헤더: %v", rec.Header())
	}
	for path, typ := range map[string]string{"/app.js": "javascript", "/app.css": "text/css", "/chr.png": "image/png", "/dsk.png": "image/png", "/SUIT-Variable.woff2": "font/woff2", "/favicon.svg": "image/svg+xml", "/daisyui.css": "text/css"} {
		rec := get(path)
		if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Type"), typ) {
			t.Errorf("%s: %d %q", path, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
	if rec := get("/없는파일"); rec.Code != 404 {
		t.Errorf("없는 파일: %d", rec.Code)
	}
	// 화면에는 인라인 스크립트가 없어야 CSP 가 막지 않는다
	if body := get("/").Body.String(); strings.Contains(body, "<script>") || strings.Contains(body, " onclick=") {
		t.Error("index.html 에 인라인 스크립트가 있다")
	}
	// 화면 HTML 이 부르는 id 는 모두 있어야 한다 (app.js 의 $("…") 가 null 이 되면 화면이 죽는다)
	js, html := get("/app.js").Body.String(), get("/").Body.String()
	for _, part := range strings.Split(js, `$("`)[1:] {
		id := part[:strings.Index(part, `"`)]
		if !strings.HasSuffix(id, "-") && !strings.Contains(html, `id="`+id+`"`) { // "v-" 처럼 뒤에 이어 붙이는 것은 건너뜀
			t.Errorf("app.js 가 쓰는 #%s 가 index.html 에 없다", id)
		}
	}
}
