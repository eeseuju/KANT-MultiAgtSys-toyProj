package langfuse

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"hrscreener/internal/trace"
)

var _ trace.Exporter = (*Client)(nil)

// Export 는 끝난 트레이스 하나를 OTLP/HTTP(JSON)로 Langfuse 에 보낸다. (trace.Exporter)
// OpenTelemetry SDK 없이 페이로드를 직접 만든다. 형식은 OTLP JSON 규칙(ID 는 16진수 문자열, 64비트 정수는 문자열)을 따른다.
func (c *Client) Export(ctx context.Context, spans []*trace.Span) error {
	if len(spans) == 0 {
		return nil
	}
	body, err := json.Marshal(otlpPayload(spans))
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/public/otel/v1/traces", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.PublicKey, c.SecretKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-langfuse-ingestion-version", "4") // 없으면 직접 보낸 데이터가 화면에 최대 10분 늦게 나온다
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("추적 전송: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		msg := string(data)
		if len(msg) > 200 {
			msg = msg[:200] + "…"
		}
		return fmt.Errorf("추적 전송: HTTP %d: %s", resp.StatusCode, msg)
	}
	// 일부만 거절돼도 200 으로 온다
	var out struct {
		PartialSuccess struct {
			RejectedSpans json.Number `json:"rejectedSpans"`
			ErrorMessage  string      `json:"errorMessage"`
		} `json:"partialSuccess"`
	}
	if json.Unmarshal(data, &out) == nil {
		if n, _ := out.PartialSuccess.RejectedSpans.Int64(); n > 0 {
			return fmt.Errorf("추적 전송: span %d개 거절: %s", n, out.PartialSuccess.ErrorMessage)
		}
	}
	return nil
}

type kv struct {
	Key   string         `json:"key"`
	Value map[string]any `json:"value"`
}

func str(k, v string) kv { return kv{k, map[string]any{"stringValue": v}} }

func otlpPayload(spans []*trace.Span) map[string]any {
	out := make([]map[string]any, len(spans))
	for i, s := range spans {
		out[i] = otlpSpan(s)
	}
	return map[string]any{"resourceSpans": []any{map[string]any{
		"resource":   map[string]any{"attributes": []kv{str("service.name", "hrscreener")}},
		"scopeSpans": []any{map[string]any{"scope": map[string]any{"name": "hrscreener"}, "spans": out}},
	}}}
}

// 우리의 종류를 Langfuse 관찰 유형으로 옮긴다.
var observationType = map[string]string{"graph": "chain", "node": "span", "generation": "generation", "tool": "tool"}

func otlpSpan(s *trace.Span) map[string]any {
	t := observationType[s.Kind]
	if t == "" {
		t = "span"
	}
	attrs := []kv{str("langfuse.observation.type", t)}
	if s.ParentID == "" {
		attrs = append(attrs, str("langfuse.trace.name", s.Name))
	}
	if s.Session != "" {
		attrs = append(attrs, str("langfuse.session.id", s.Session))
	}
	if s.Err != "" {
		attrs = append(attrs, str("langfuse.observation.level", "ERROR"), str("langfuse.observation.status_message", s.Err))
	}
	if s.Model != "" {
		attrs = append(attrs, str("langfuse.observation.model.name", s.Model))
	}
	if s.HasUsage {
		u, _ := json.Marshal(map[string]int{"input": s.InputTokens, "output": s.OutputTokens})
		attrs = append(attrs, str("langfuse.observation.usage_details", string(u)))
	}
	if s.PromptName != "" {
		attrs = append(attrs, str("langfuse.observation.metadata.prompt_name", s.PromptName))
	}
	for k, v := range s.Meta {
		attrs = append(attrs, str("langfuse.observation.metadata."+k, v))
	}

	span := map[string]any{
		"traceId":           s.TraceID,
		"spanId":            s.SpanID,
		"name":              s.Name,
		"kind":              1, // SPAN_KIND_INTERNAL
		"startTimeUnixNano": strconv.FormatInt(s.StartTime.UnixNano(), 10),
		"endTimeUnixNano":   strconv.FormatInt(s.EndTime.UnixNano(), 10),
		"attributes":        attrs,
	}
	if s.ParentID != "" {
		span["parentSpanId"] = s.ParentID
	}
	if s.Err != "" {
		span["status"] = map[string]any{"code": 2, "message": s.Err} // STATUS_CODE_ERROR
	}
	return span
}
