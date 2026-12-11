// [어댑터] Package googleauth 는 Google Drive MCP 서버의 OAuth 로그인과 토큰 저장을 맡는다.
// Notion(notionauth)과 달리 Google 은 미리 만든 클라이언트(GOOGLE_CLIENT_ID/SECRET)로 로그인한다.
// 로그인은 사람이 브라우저로 한 번(cmd/drive-login), 서버는 저장된 토큰을 읽어 쓰고 갱신한다.
package googleauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

const (
	Endpoint    = "https://drivemcp.googleapis.com/mcp/v1"
	DefaultPath = ".tokens/google.json"
	scope       = "https://www.googleapis.com/auth/drive.readonly" // 읽기만. 쓰기 권한은 요청하지 않는다
	callback    = "127.0.0.1:8766"
)

// ErrNotLoggedIn 은 저장된 토큰이 없을 때의 에러다.
var ErrNotLoggedIn = errors.New("Google 로그인이 필요하다: go run ./cmd/drive-login")

func config() (*oauth2.Config, error) {
	id, secret := os.Getenv("GOOGLE_CLIENT_ID"), os.Getenv("GOOGLE_CLIENT_SECRET")
	if id == "" {
		return nil, errors.New("GOOGLE_CLIENT_ID 가 비어 있다 (.env). Google Cloud 콘솔에서 데스크톱 클라이언트를 만든다")
	}
	return &oauth2.Config{
		ClientID: id, ClientSecret: secret, Endpoint: google.Endpoint,
		RedirectURL: "http://" + callback + "/callback", Scopes: []string{scope},
	}, nil
}

// persisting 은 토큰이 갱신되면 파일에 다시 쓴다. 갱신은 한 번에 하나만 일어난다.
type persisting struct {
	path string
	mu   sync.Mutex
	last *oauth2.Token
	base oauth2.TokenSource
}

func write(path string, t *oauth2.Token) error {
	b, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp" // 쓰다 끊겨도 기존 토큰이 깨지지 않게 임시 파일에 쓰고 바꾼다
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (p *persisting) Token() (*oauth2.Token, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	t, err := p.base.Token()
	if err != nil {
		return nil, err
	}
	if p.last == nil || t.AccessToken != p.last.AccessToken {
		p.last = t
		if err := write(p.path, t); err != nil {
			return nil, fmt.Errorf("토큰 저장 실패: %w", err)
		}
	}
	return t, nil
}

// handler 는 MCP 전송 계층이 쓰는 인증 핸들러다. 서버는 대화형으로 로그인할 수 없으므로 401 이면 에러로 알린다.
type handler struct{ ts oauth2.TokenSource }

func (h handler) TokenSource(context.Context) (oauth2.TokenSource, error) { return h.ts, nil }
func (handler) Authorize(_ context.Context, _ *http.Request, resp *http.Response) error {
	resp.Body.Close()
	return fmt.Errorf("Drive 가 인증을 거부했다(토큰 만료·취소 또는 클라이언트 설정). 다시 로그인: go run ./cmd/drive-login -relogin")
}

var _ auth.OAuthHandler = handler{}

// Handler 는 저장된 토큰으로 요청을 인증하는 핸들러를 만든다.
func Handler(path string) (auth.OAuthHandler, error) {
	cfg, err := config()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotLoggedIn
	}
	if err != nil {
		return nil, err
	}
	var t oauth2.Token
	if err := json.Unmarshal(b, &t); err != nil || t.AccessToken == "" {
		return nil, fmt.Errorf("토큰 파일이 깨졌다 (%s). 다시 로그인: go run ./cmd/drive-login -relogin", path)
	}
	return handler{ts: &persisting{path: path, last: &t, base: cfg.TokenSource(context.Background(), &t)}}, nil
}

// Login 은 브라우저로 로그인하고 토큰을 path 에 저장한다. 표준 출력으로 안내한다.
func Login(ctx context.Context, path string) error {
	cfg, err := config()
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", callback)
	if err != nil {
		return fmt.Errorf("콜백 포트 %s 열기 실패: %w", callback, err)
	}
	defer ln.Close()

	verifier, state := oauth2.GenerateVerifier(), oauth2.GenerateVerifier()
	got := make(chan url.Values, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/callback" || q.Get("state") != state || q.Get("code") == "" {
			http.Error(w, "로그인 실패: "+q.Get("error"), http.StatusBadRequest)
			return
		}
		fmt.Fprintln(w, "로그인 완료. 이 창은 닫아도 됩니다.")
		select {
		case got <- q:
		default:
		}
	})}
	go srv.Serve(ln)
	defer srv.Close()

	// offline + consent: 갱신 토큰을 받으려면 필요하다
	u := cfg.AuthCodeURL(state, oauth2.AccessTypeOffline, oauth2.S256ChallengeOption(verifier), oauth2.SetAuthURLParam("prompt", "consent"))
	fmt.Println("브라우저에서 Google 로그인을 승인하세요. 열리지 않으면 아래 주소를 직접 여세요:")
	fmt.Println(u)
	if runtime.GOOS == "windows" { // 주소의 & 가 셸에 먹히지 않도록 셸을 거치지 않는다
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start()
	}
	select {
	case q := <-got:
		t, err := cfg.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(verifier))
		if err != nil {
			return fmt.Errorf("토큰 교환 실패: %w", err)
		}
		if t.RefreshToken == "" {
			return errors.New("갱신 토큰을 받지 못했다. 클라이언트가 데스크톱 유형인지, 이미 승인한 앱이면 Google 계정의 연결된 앱에서 해제 후 다시 시도")
		}
		return write(path, t)
	case <-time.After(3 * time.Minute):
		return errors.New("3분 안에 로그인하지 않았다")
	case <-ctx.Done():
		return ctx.Err()
	}
}
