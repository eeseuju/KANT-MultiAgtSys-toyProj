package langfuse

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"hrscreener/internal/trace"
)

func sampleSpans() (root, gen *trace.Span) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	root = &trace.Span{TraceID: strings.Repeat("a", 32), SpanID: strings.Repeat("1", 16), Kind: "graph", Name: "graph", Session: "접수-1", StartTime: t0, EndTime: t0.Add(time.Second)}
	gen = &trace.Span{
		TraceID: root.TraceID, SpanID: strings.Repeat("2", 16), ParentID: root.SpanID, Kind: "generation", Name: "llm:tech", Session: "접수-1",
		StartTime: t0, EndTime: t0.Add(time.Second / 2),
		Model: "m1", InputTokens: 10, OutputTokens: 4, HasUsage: true, PromptName: "tech", Err: "LLM 서버 오류: HTTP 429",
		Meta: map[string]string{"http_status": "429"},
	}
	return
}

// attrs 는 한 span 의 속성을 이름→값으로 풀어 준다.
func attrs(span map[string]any) map[string]string {
	out := map[string]string{}
	for _, a := range span["attributes"].([]any) {
		m := a.(map[string]any)
		out[m["key"].(string)] = m["value"].(map[string]any)["stringValue"].(string)
	}
	return out
}

func TestExportRequestShape(t *testing.T) {
	var gotPath, gotCT, gotVer, gotUser, gotPass string
	var payload map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotCT, gotVer = r.URL.Path, r.Header.Get("Content-Type"), r.Header.Get("x-langfuse-ingestion-version")
		gotUser, gotPass, _ = r.BasicAuth()
		json.NewDecoder(r.Body).Decode(&payload)
		io.WriteString(w, `{}`)
	}))
	defer ts.Close()

	root, gen := sampleSpans()
	if err := New(ts.URL, "pk", "sk").Export(context.Background(), []*trace.Span{root, gen}); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/api/public/otel/v1/traces" || gotCT != "application/json" || gotVer != "4" || gotUser != "pk" || gotPass != "sk" {
		t.Errorf("요청: %q %q %q %q %q", gotPath, gotCT, gotVer, gotUser, gotPass)
	}

	rs := payload["resourceSpans"].([]any)[0].(map[string]any)
	spans := rs["scopeSpans"].([]any)[0].(map[string]any)["spans"].([]any)
	if len(spans) != 2 {
		t.Fatalf("span %d개", len(spans))
	}
	r, g := spans[0].(map[string]any), spans[1].(map[string]any)

	// OTLP JSON 규칙: ID 는 16진수 문자열, 64비트 시각은 문자열
	if r["traceId"] != root.TraceID || r["spanId"] != root.SpanID {
		t.Errorf("뿌리 ID: %v %v", r["traceId"], r["spanId"])
	}
	if _, has := r["parentSpanId"]; has {
		t.Errorf("뿌리에는 parentSpanId 가 없어야 함")
	}
	if g["parentSpanId"] != root.SpanID {
		t.Errorf("자식의 parentSpanId = %v", g["parentSpanId"])
	}
	if r["startTimeUnixNano"] != "1767225600000000000" {
		t.Errorf("startTimeUnixNano = %v (문자열이어야 함)", r["startTimeUnixNano"])
	}
	if _, has := r["status"]; has {
		t.Errorf("성공 span 에는 status 가 없어야 함")
	}

	ra, ga := attrs(r), attrs(g)
	if ra["langfuse.observation.type"] != "chain" || ra["langfuse.trace.name"] != "graph" || ra["langfuse.session.id"] != "접수-1" {
		t.Errorf("뿌리 속성: %v", ra)
	}
	if _, has := ga["langfuse.trace.name"]; has {
		t.Errorf("trace.name 은 뿌리에만")
	}
	if ga["langfuse.observation.type"] != "generation" || ga["langfuse.observation.model.name"] != "m1" ||
		ga["langfuse.observation.usage_details"] != `{"input":10,"output":4}` ||
		ga["langfuse.observation.level"] != "ERROR" || ga["langfuse.observation.status_message"] != "LLM 서버 오류: HTTP 429" ||
		ga["langfuse.observation.metadata.prompt_name"] != "tech" || ga["langfuse.observation.metadata.http_status"] != "429" {
		t.Errorf("generation 속성: %v", ga)
	}
	if st := g["status"].(map[string]any); st["code"] != float64(2) {
		t.Errorf("status = %v", st)
	}
	// 입력, 출력 속성은 어디에도 없다
	for k := range ga {
		if strings.Contains(k, "input.") && k != "langfuse.observation.usage_details" || strings.HasSuffix(k, ".input") || strings.HasSuffix(k, ".output") {
			t.Errorf("입력/출력 속성이 있으면 안 됨: %s", k)
		}
	}
}

func TestExportErrors(t *testing.T) {
	root, _ := sampleSpans()
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{"인증 실패", 401, `{"message":"Invalid credentials"}`, "HTTP 401"},
		{"일부 거절", 200, `{"partialSuccess":{"rejectedSpans":"2","errorMessage":"bad"}}`, "span 2개 거절"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				io.WriteString(w, tt.body)
			}))
			defer ts.Close()
			err := New(ts.URL, "pk", "sk").Export(context.Background(), []*trace.Span{root})
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want %q 포함", err, tt.wantErr)
			}
		})
	}
}

func TestExportEmptyDoesNotCall(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("호출되면 안 됨") }))
	defer ts.Close()
	if err := New(ts.URL, "pk", "sk").Export(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
}
