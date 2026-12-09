package langfuse

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hrscreener/prompts"
)

func newRemote(t *testing.T, h http.HandlerFunc) *Remote {
	t.Helper()
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return &Remote{Client: New(ts.URL, "pk", "sk"), TTL: time.Minute}
}

func TestRemoteCachesUntilTTL(t *testing.T) {
	var hits atomic.Int32
	r := newRemote(t, func(w http.ResponseWriter, req *http.Request) {
		hits.Add(1)
		io.WriteString(w, `{"type":"text","prompt":"원격판","version":1,"labels":[]}`)
	})
	var clock = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r.now = func() time.Time { return clock }
	for i := 0; i < 3; i++ {
		if got, err := r.Get(context.Background(), "tech"); err != nil || got != "원격판" {
			t.Fatalf("got %q, %v", got, err)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("TTL 안에서는 한 번만 가져와야 함: %d", hits.Load())
	}
	clock = clock.Add(61 * time.Second)
	r.Get(context.Background(), "tech")
	if hits.Load() != 2 {
		t.Fatalf("TTL 이 지나면 다시 가져와야 함: %d", hits.Load())
	}
}

func TestRemoteFallsBackToEmbedded(t *testing.T) {
	var hits atomic.Int32
	r := newRemote(t, func(w http.ResponseWriter, req *http.Request) {
		hits.Add(1)
		http.Error(w, "boom", http.StatusInternalServerError)
	})
	var gotName string
	var gotErr error
	r.OnFallback = func(name string, err error) { gotName, gotErr = name, err }

	got, err := r.Get(context.Background(), "tech")
	want, _ := prompts.Get("tech")
	if err != nil || got != want {
		t.Fatalf("내장 프롬프트가 와야 함: %v", err)
	}
	if gotName != "tech" || gotErr == nil || !strings.Contains(gotErr.Error(), "HTTP 500") {
		t.Errorf("OnFallback: %q %v", gotName, gotErr)
	}
	r.Get(context.Background(), "tech")
	if hits.Load() != 2 {
		t.Errorf("실패는 기억하지 않고 다시 시도해야 함: %d", hits.Load())
	}
}

func TestRemoteBothFail(t *testing.T) {
	r := newRemote(t, func(w http.ResponseWriter, req *http.Request) { http.Error(w, "x", 404) })
	r.OnFallback = func(string, error) { t.Error("대신할 것이 없으면 알리지 않는다") }
	_, err := r.Get(context.Background(), "없는이름")
	if err == nil || !strings.Contains(err.Error(), "HTTP 404") || !strings.Contains(err.Error(), "없음") {
		t.Fatalf("두 원인이 모두 있어야 함: %v", err)
	}
}

func TestRemoteContextCancelFallsBack(t *testing.T) {
	r := newRemote(t, func(w http.ResponseWriter, req *http.Request) { <-req.Context().Done() })
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	var fellBack error
	r.OnFallback = func(_ string, err error) { fellBack = err }
	if _, err := r.Get(ctx, "hr"); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(fellBack, context.DeadlineExceeded) {
		t.Fatalf("제한 시간 초과가 이유로 남아야 함: %v", fellBack)
	}
}

// 서브팀과 토론팀이 동시에 부르므로 -race 로도 돌려 본다.
func TestRemoteConcurrent(t *testing.T) {
	r := newRemote(t, func(w http.ResponseWriter, req *http.Request) {
		io.WriteString(w, `{"type":"text","prompt":"p","version":1,"labels":[]}`)
	})
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := r.Get(context.Background(), "tech"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
}
