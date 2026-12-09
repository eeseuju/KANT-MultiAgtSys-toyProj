package langfuse

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"
	"hrscreener/prompts"
)

// Remote 는 Langfuse 에서 프롬프트를 가져오는 prompts.Source 다.
// 가져온 것은 TTL 동안 기억하고, 가져오지 못하면 실행 파일에 포함된 프롬프트로 대신한다.
type Remote struct {
	Client     *Client
	Label      string                       // 비면 production
	TTL        time.Duration                // 0 이면 60초
	OnFallback func(name string, err error) // 대신한 사실을 알린다. nil 이면 log 로 남긴다
}
