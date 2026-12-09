package langfuse

import (
	"context"
	"errors"
	"hrscreener/prompts"
	"log"
	"sync"
	"time"
)

// Remote 는 Langfuse 에서 프롬프트를 가져오는 prompts.Source 다.
// 가져온 것은 TTL 동안 기억하고, 가져오지 못하면 실행 파일에 포함된 프롬프트로 대신한다.
type Remote struct {
	Client     *Client
	Label      string                       // 비면 production
	TTL        time.Duration                // 0 이면 60초
	OnFallback func(name string, err error) // 대신한 사실을 알린다. nil 이면 log 로 남긴다
	now        func() time.Time             // nil 이면 time.Now
	mu         sync.Mutex
	cache      map[string]cached
}

type cached struct {
	text    string
	expires time.Time
}

var _ prompts.Source = (*Remote)(nil)

func (r *Remote) Get(ctx context.Context, name string) (string, error) {
	now := time.Now
	if r.now != nil {
		now = r.now
	}
	r.mu.Lock()
	c, ok := r.cache[name]
	r.mu.Unlock()
	if ok && now().Before(c.expires) {
		return c.text, nil
	}

	text, err := r.Client.Prompt(ctx, name, r.Label)
	if err != nil {
		local, lerr := prompts.Get(name)
		if lerr != nil {
			return "", errors.Join(err, lerr)
		}
		if r.OnFallback != nil {
			r.OnFallback(name, err)
		} else {
			log.Printf("Langfuse 프롬프트 %q 를 가져오지 못해 내장 프롬프트를 쓴다: %v", name, err)
		}
		return local, nil // 실패는 기억하지 않는다. 다음 호출에서 다시 시도한다
	}

	ttl := r.TTL
	if ttl == 0 {
		ttl = 60 * time.Second
	}
	r.mu.Lock()
	if r.cache == nil {
		r.cache = map[string]cached{}
	}
	r.cache[name] = cached{text: text, expires: now().Add(ttl)}
	r.mu.Unlock()
	return text, nil
}
