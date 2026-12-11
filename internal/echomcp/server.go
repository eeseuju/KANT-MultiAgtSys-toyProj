// [서비스] Package echomcp 는 "작은 시험"용 MCP 서버다. 도구는 echo 하나뿐이다.
package echomcp

import (
	"context"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// EchoInput 은 echo 도구가 받는 값. json 태그가 JSON 키 이름, jsonschema 태그가 도구 설명이 된다.
type EchoInput struct {
	Text string `json:"text" jsonschema:"그대로 돌려받을 문장"`
}

// EchoOutput 은 echo 도구가 돌려주는 값.
type EchoOutput struct {
	Text string `json:"text" jsonschema:"입력 그대로의 문장"`
}

func echo(ctx context.Context, req *mcp.CallToolRequest, in EchoInput) (*mcp.CallToolResult, EchoOutput, error) {
	return nil, EchoOutput{Text: in.Text}, nil
}

// NewServer 는 echo 도구 하나를 가진 MCP 서버를 만든다.
func NewServer() *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "echo-mcp", Version: "v0.1.0"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "echo", Description: "받은 문장을 그대로 돌려준다"}, echo)
	return s
}

// NewHandler 는 서버를 Streamable HTTP 로 내보내는 http.Handler 를 만든다.
func NewHandler(s *mcp.Server) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil)
}
