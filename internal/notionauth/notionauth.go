// [어댑터] Package notionauth 는 Notion 호스팅 MCP 서버의 OAuth 로그인과 토큰 저장을 맡는다.
// 로그인은 사람이 브라우저로 한 번(cmd/notion-login), 서버는 저장된 토큰을 읽어 쓰고 갱신한다.
package notionauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

const (
	Endpoint     = "https://mcp.notion.com/mcp"
	DefaultPath  = ".tokens/notion.json"
	callbackAddr = "127.0.0.1:8765"
	callbackURL  = "http://" + callbackAddr + "/callback"
)

// ErrNotLoggedIn 은 저장된 토큰이 없을 때의 에러다.
var ErrNotLoggedIn = errors.New("Notion 로그인이 필요하다: go run ./cmd/notion-login")

// saved 는 파일에 남기는 내용이다. 클라이언트 ID 를 잃으면 이전 승인이 고아가 되므로 토큰과 함께 둔다.
type saved struct {
	ClientID string        `json:"client_id"`
	AuthURL  string        `json:"auth_url"`
	TokenURL string        `json:"token_url"`
	Token    *oauth2.Token `json:"token"`
}

// store 는 토큰이 갱신될 때마다 파일에 다시 쓴다. 갱신하면 이전 refresh token 이 폐기되기 때문이다.
type store struct {
	path string
	mu   sync.Mutex
	cur  saved
}

func (s *store) write(v saved) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp" // 쓰다 끊겨도 기존 토큰이 깨지지 않게 임시 파일에 쓰고 바꾼다
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// persisting 은 토큰 소스를 감싸 새 토큰이 나오면 저장한다. 갱신은 한 번에 하나만 일어난다.
type persisting struct {
	st   *store
	base oauth2.TokenSource
}

func (p *persisting) Token() (*oauth2.Token, error) {
	p.st.mu.Lock()
	defer p.st.mu.Unlock()
	t, err := p.base.Token()
	if err != nil {
		return nil, err
	}
	if p.st.cur.Token == nil || t.AccessToken != p.st.cur.Token.AccessToken {
		p.st.cur.Token = t
		if err := p.st.write(p.st.cur); err != nil {
			return nil, fmt.Errorf("토큰 저장 실패: %w", err)
		}
	}
	return t, nil
}

// Handler 는 저장된 토큰으로 요청을 인증하는 핸들러를 만든다. 토큰이 없거나 만료돼 되돌릴 수 없으면 ErrNotLoggedIn 이다.
func Handler(path string) (auth.OAuthHandler, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotLoggedIn
	}
	if err != nil {
		return nil, err
	}
	st := &store{path: path}
	if err := json.Unmarshal(b, &st.cur); err != nil || st.cur.Token == nil || st.cur.ClientID == "" {
		return nil, fmt.Errorf("토큰 파일이 깨졌다 (%s). 다시 로그인: go run ./cmd/notion-login", path)
	}
	cfg := &oauth2.Config{
		ClientID: st.cur.ClientID,
		Endpoint: oauth2.Endpoint{AuthURL: st.cur.AuthURL, TokenURL: st.cur.TokenURL, AuthStyle: oauth2.AuthStyleInParams},
	}
	ts := &persisting{st: st, base: cfg.TokenSource(context.Background(), st.cur.Token)}
	// 서버는 대화형으로 로그인할 수 없다. 401 이 나면 에러로 알린다.
	h, err := auth.NewAuthorizationCodeHandler(&auth.AuthorizationCodeHandlerConfig{
		PreregisteredClient: &oauthex.ClientCredentials{ClientID: st.cur.ClientID},
		RedirectURL:         callbackURL,
		AuthorizationCodeFetcher: func(context.Context, *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
			return nil, ErrNotLoggedIn
		},
		InitialTokenSource: ts,
	})
	return h, err
}

// Login 은 브라우저로 로그인하고 토큰을 path 에 저장한다. 표준 출력으로 안내한다.
func Login(ctx context.Context, path string) error {
	st := &store{path: path}
	h, err := auth.NewAuthorizationCodeHandler(&auth.AuthorizationCodeHandlerConfig{
		DynamicClientRegistrationConfig: &auth.DynamicClientRegistrationConfig{
			Metadata: &oauthex.ClientRegistrationMetadata{
				ClientName:              "hrscreener (study)",
				RedirectURIs:            []string{callbackURL},
				GrantTypes:              []string{"authorization_code", "refresh_token"},
				ResponseTypes:           []string{"code"},
				TokenEndpointAuthMethod: "none",
			},
		},
		RedirectURL:              callbackURL,
		RequestRefreshToken:      true,
		AuthorizationCodeFetcher: browserFetcher,
		NewTokenSource: func(c context.Context, cfg *oauth2.Config, tok *oauth2.Token) (oauth2.TokenSource, error) {
			st.cur = saved{ClientID: cfg.ClientID, AuthURL: cfg.Endpoint.AuthURL, TokenURL: cfg.Endpoint.TokenURL, Token: tok}
			if err := st.write(st.cur); err != nil {
				return nil, err
			}
			return &persisting{st: st, base: cfg.TokenSource(c, tok)}, nil
		},
	})
	if err != nil {
		return err
	}
	// 로그인을 시작시키려면 인증이 필요한 요청 하나가 401 을 받아야 한다. 그 응답으로 Authorize 를 부른다.
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, Endpoint, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusUnauthorized {
		resp.Body.Close()
		return fmt.Errorf("예상과 달리 %s 응답", resp.Status)
	}
	return h.Authorize(ctx, req, resp)
}

// browserFetcher 는 인증 주소를 열고, 127.0.0.1 로 돌아오는 code 를 받는다.
func browserFetcher(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
	ln, err := net.Listen("tcp", callbackAddr)
	if err != nil {
		return nil, fmt.Errorf("콜백 포트 %s 열기 실패: %w", callbackAddr, err)
	}
	defer ln.Close()
	got := make(chan *auth.AuthorizationResult, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/callback" || q.Get("code") == "" {
			http.Error(w, "code 없음: "+q.Get("error"), http.StatusBadRequest)
			return
		}
		fmt.Fprintln(w, "로그인 완료. 이 창은 닫아도 됩니다.")
		select {
		case got <- &auth.AuthorizationResult{Code: q.Get("code"), State: q.Get("state"), Iss: q.Get("iss")}:
		default:
		}
	})}
	go srv.Serve(ln)
	defer srv.Close()

	fmt.Println("브라우저에서 Notion 로그인을 승인하세요. 열리지 않으면 아래 주소를 직접 여세요:")
	fmt.Println(args.URL)
	if runtime.GOOS == "windows" { // 주소의 & 가 셸에 먹히지 않도록 셸을 거치지 않는다
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", args.URL).Start()
	}
	select {
	case r := <-got:
		return r, nil
	case <-time.After(3 * time.Minute):
		return nil, errors.New("3분 안에 로그인하지 않았다")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
