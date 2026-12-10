package mcpclient

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"hrscreener/internal/publish"
	"hrscreener/internal/trace"
)

const notionCreatePages = "notion-create-pages"

// Notion 은 결과를 Notion 데이터베이스의 행(지원자 한 명 = 페이지 하나)으로 발행한다. publish.Publisher 를 만족한다.
// 호출할 때마다 연결하고 닫는다. 같은 접수를 두 번 발행하면 행이 두 개 생긴다. (shortcut: 재시도 중복 방지는 없다, 필요해지면 접수 ID 로 먼저 조회한다)
type Notion struct {
	Endpoint     string            // 예: https://mcp.notion.com/mcp
	DataSourceID string            // 행을 넣을 데이터 소스 ID (cmd/notion-setup 이 알려 준다)
	Auth         auth.OAuthHandler // 로그인 토큰. 시험 서버에서는 nil
	Timeout      time.Duration     // 0 이면 30초
}

var _ publish.Publisher = (*Notion)(nil)

// notionURL 은 응답 글에서 만들어진 페이지 주소를 찾는다.
var notionURL = regexp.MustCompile(`https://[a-z.]*notion\.(?:com|so)/[^\s"'\\<>]+`)

func (n *Notion) Publish(ctx context.Context, d publish.Dossier) (loc string, err error) {
	ctx, span := trace.Start(ctx, "tool", notionCreatePages)
	defer func() { span.End(err) }()
	timeout := n.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	client := mcp.NewClient(&mcp.Implementation{Name: "hrscreener", Version: "v0.1.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: n.Endpoint, OAuthHandler: n.Auth, HTTPClient: &http.Client{Timeout: timeout},
	}, nil)
	if err != nil {
		return "", fmt.Errorf("Notion MCP 연결 실패: %w", err)
	}
	defer session.Close()

	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: notionCreatePages,
		Arguments: map[string]any{
			"parent":      map[string]any{"type": "data_source_id", "data_source_id": n.DataSourceID},
			"pages":       []any{map[string]any{"properties": notionProps(d), "content": d.Markdown}},
			"allow_async": false, // 주소를 바로 돌려받아야 한다
		},
	})
	if err != nil {
		return "", fmt.Errorf("Notion MCP 호출 실패: %w", err)
	}
	text := textOf(res.Content)
	if res.IsError {
		return "", fmt.Errorf("Notion MCP 도구 오류: %s", text)
	}
	if loc = notionURL.FindString(text); loc == "" {
		return "", fmt.Errorf("Notion 응답에서 페이지 주소를 찾지 못했다: %s", text)
	}
	return loc, nil
}

// notionProps 는 데이터베이스 열(publish.NotionDBSchema)에 맞춘 값이다. 빈 값은 보내지 않는다.
func notionProps(d publish.Dossier) map[string]any {
	p := map[string]any{"이름": d.Applicant, "경력": d.Years, "합의": "__NO__", "접수 ID": d.ID}
	if d.Consensus {
		p["합의"] = "__YES__"
	}
	for k, v := range map[string]string{"직무": d.Role, "판정": strings.TrimSpace(d.Decision), "연봉 검증": d.Salary} {
		if v != "" {
			p[k] = v
		}
	}
	return p
}
