package api

import (
	"sync"
	"time"
)

// limiter 는 키(IP)마다 창(window) 하나 동안 max 번까지만 허락한다.
type limiter struct {
	mu      sync.Mutex
	max     int
	window  time.Duration
	maxKeys int // 낯선 IP 가 계속 와도 메모리가 무한히 늘지 않게 이 수를 넘으면 지난 창의 기록을 지운다.
	now     func() time.Time
	hits    map[string]*hitWindow
}

type hitWindow struct {
	start time.Time
	n     int
}

// [응용] 창 안의 횟수를 세는 요청 제한기를 만든다.
func newLimiter(max int, window time.Duration, now func() time.Time) *limiter {
	return &limiter{max: max, window: window, maxKeys: 10000, now: now, hits: map[string]*hitWindow{}}
}

// [응용] allow 는 허락 여부를 돌려준다. 거절이면 몇 초 뒤에 다시 오면 되는지도 돌려준다.
func (l *limiter) allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if len(l.hits) > l.maxKeys {
		for k, h := range l.hits {
			if now.Sub(h.start) >= l.window {
				delete(l.hits, k)
			}
		}
	}
	h := l.hits[key]
	if h == nil || now.Sub(h.start) >= l.window {
		l.hits[key] = &hitWindow{start: now, n: 1}
		return true, 0
	}
	if h.n >= l.max {
		return false, l.window - now.Sub(h.start)
	}
	h.n++
	return true, 0
}

// [응용] exceeded 는 key 가 지금 창에서 이미 max 번을 채웠는지 본다. 횟수를 올리지는 않는다.
// "실패한 횟수만 세는" 용도(allow 로 올리고 exceeded 로 막는다)에 쓴다.
func (l *limiter) exceeded(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	h := l.hits[key]
	if h == nil || now.Sub(h.start) >= l.window || h.n < l.max {
		return false, 0
	}
	return true, l.window - now.Sub(h.start)
}
