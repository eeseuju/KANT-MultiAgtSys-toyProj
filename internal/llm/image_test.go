package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTPChatSendsImagesAsContentParts(t *testing.T) {
	var got struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &got)
		w.Write([]byte(`{"model":"m","choices":[{"message":{"role":"assistant","content":"읽은 글"}}]}`))
	}))
	defer srv.Close()

	l := NewHTTP(srv.URL, "k", "m")
	resp, err := l.Chat(context.Background(), []Message{
		{Role: "system", Content: "글자만 옮겨라"},
		{Role: "user", Content: "이미지", Images: []Image{{MIME: "image/jpeg", Data: []byte{0xff, 0xd8, 0xff}}}},
	})
	if err != nil || resp.Text != "읽은 글" {
		t.Fatalf("응답: %+v %v", resp, err)
	}
	if string(got.Messages[0].Content) != `"글자만 옮겨라"` {
		t.Errorf("이미지 없는 메시지는 문자열 그대로여야 한다: %s", got.Messages[0].Content)
	}
	c := string(got.Messages[1].Content)
	if !strings.Contains(c, `"type":"image_url"`) || !strings.Contains(c, `data:image/jpeg;base64,/9j/`) || !strings.Contains(c, `"type":"text"`) {
		t.Errorf("이미지 메시지는 [글, 이미지] 목록이어야 한다: %s", c)
	}
}
