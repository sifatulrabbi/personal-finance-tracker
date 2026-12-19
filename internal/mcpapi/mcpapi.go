package mcpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"sync/atomic"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"simply-finance/internal/app"
	"simply-finance/internal/auth"
	"simply-finance/internal/ledger"
)

type Caller struct {
	Client    auth.TokenClient
	RequestID string
}

type API struct {
	finance *app.Service
	logger  *slog.Logger
	server  *mcp.Server
	tools   map[string]bool
	handler http.Handler
}

func New(finance *app.Service, logger *slog.Logger) *API {
	if logger == nil {
		logger = slog.Default()
	}
	a := &API{finance: finance, logger: logger, tools: map[string]bool{}}
	a.server = mcp.NewServer(&mcp.Implementation{Name: "simply-finance", Version: "1"}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
	})
	a.server.AddReceivingMiddleware(a.observe)
	a.walletTools()
	a.categoryTools()
	a.handler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return a.server }, &mcp.StreamableHTTPOptions{
		Stateless:                  true,
		JSONResponse:               true,
		DisableLocalhostProtection: true,
	})
	return a
}

func (a *API) Serve(w http.ResponseWriter, r *http.Request, body []byte, caller Caller) {
	current := &call{caller: caller, request: r.Context()}
	r = r.WithContext(context.WithValue(r.Context(), callKey{}, current))
	r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	a.handler.ServeHTTP(w, r)
	if isToolCall(body) && current.claim() {
		result := resultInvalidArguments
		if current.abandoned() {
			result = resultCanceled
		}
		a.logLine(current, unknownTool, result)
	}
}

func isToolCall(body []byte) bool {
	var message map[string]json.RawMessage
	var method string
	return json.Unmarshal(body, &message) == nil && json.Unmarshal(message["method"], &method) == nil && method == toolCallMethod
}

type callKey struct{}

type call struct {
	caller  Caller
	request context.Context
	claimed atomic.Bool
	result  string
}

func (c *call) claim() bool { return c.claimed.CompareAndSwap(false, true) }

func (c *call) abandoned() bool { return c.request.Err() != nil }

const (
	resultOK               = "ok"
	resultInternal         = "internal"
	resultInvalidArguments = "invalid_arguments"
	resultCanceled         = "canceled"
	resultUnknownTool      = "unknown_tool"

	toolCallMethod = "tools/call"
	unknownTool    = "unknown"
)

var errAbandoned = &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "The client disconnected before the tool started."}

var errUnexpected = errors.New("Something went wrong on the server. Try again.")

func addReadTool[In, Out any](a *API, name, description string, run func(context.Context, In) (Out, error)) {
	closedWorld := false
	tool := &mcp.Tool{Name: name, Description: description, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &closedWorld}}
	a.tools[name] = true
	mcp.AddTool(a.server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		current := ctx.Value(callKey{}).(*call)
		out, e := run(ctx, in)
		var known *ledger.Error
		switch {
		case e == nil:
			current.result = resultOK
		case errors.As(e, &known):
			current.result, e = known.Code, known
		default:
			current.result = resultInternal
			a.logger.Error("mcp tool failed", "tool", name, "error_type", fmt.Sprintf("%T", e), "request_id", current.caller.RequestID)
			e = errUnexpected
		}
		return nil, out, e
	})
}

func (a *API) observe(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, request mcp.Request) (result mcp.Result, e error) {
		current := ctx.Value(callKey{}).(*call)
		if method == toolCallMethod && !current.claim() {
			return nil, errAbandoned
		}
		defer func() {
			if recover() != nil {
				current.result = resultInternal
				a.logger.Error("mcp handler panicked", "stack", string(debug.Stack()), "request_id", current.caller.RequestID)
				result, e = nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: errUnexpected.Error()}
			}
			a.logCall(current, request)
		}()
		if method == toolCallMethod && current.abandoned() {
			current.result = resultCanceled
			return nil, errAbandoned
		}
		result, e = next(ctx, method, request)
		var protocol *jsonrpc.Error
		if e != nil && method == toolCallMethod && !errors.As(e, &protocol) {
			current.result = resultInternal
			a.logger.Error("mcp tool failed", "error_type", fmt.Sprintf("%T", e), "request_id", current.caller.RequestID)
			e = &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: errUnexpected.Error()}
		}
		return result, e
	}
}

func (a *API) logCall(current *call, request mcp.Request) {
	toolCall, ok := request.(*mcp.CallToolRequest)
	if !ok {
		return
	}
	tool, result := toolCall.Params.Name, current.result
	if !a.tools[tool] {
		tool, result = unknownTool, resultUnknownTool
	} else if result == "" {
		result = resultInvalidArguments
	}
	a.logLine(current, tool, result)
}

func (a *API) logLine(current *call, tool, result string) {
	a.logger.Info("mcp tool call", "token", current.caller.Client.Name, "tool", tool, "result", result, "request_id", current.caller.RequestID)
}
