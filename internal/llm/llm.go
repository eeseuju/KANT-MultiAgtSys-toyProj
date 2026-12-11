// [어댑터] Package llm 은 LLM 호출을 인터페이스 뒤에 숨긴다. 실제 구현(HTTPLlm, HTTP 로 부름)과 가짜 구현(Mock)이 있다.
package llm

import (
	"context"
	"fmt"
)

// Message 는 대화의 한 줄. Role 은 "system", "user", "assistant".
type Message struct {
	Role    string
	Content string
	Images  []Image // 이미지를 함께 보낼 때(이미지를 이해하는 모델만). 대부분은 비어 있다
}

// Image 는 메시지에 붙이는 이미지 하나. MIME 은 "image/jpeg" 같은 값.
type Image struct {
	MIME string
	Data []byte
}

// Usage 는 한 번 호출해서 쓴 토큰 수.
type Usage struct {
	InputTokens  int
	OutputTokens int
}

// Response 는 LLM 이 돌려준 답과 부가 정보.
type Response struct {
	Text  string
	Usage Usage
	Model string
}

// Llm 은 노드가 LLM 을 부르는 약속. 노드는 이것만 알고, 실제인지 가짜인지 모른다.
type Llm interface {
	Chat(ctx context.Context, msgs []Message) (Response, error)
}

// APIError 는 서버가 200 이 아닌 상태로 답했을 때의 에러. 429(쿼터 초과)도 여기에 담기고, 자동으로 재시도하지 않는다.
type APIError struct {
	StatusCode int
	Body       string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("LLM 서버 오류: HTTP %d: %s", e.StatusCode, e.Body)
}
