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
	writes  map[string]bool
	handler http.Handler
}

func New(finance *app.Service, logger *slog.Logger) *API {
	if logger == nil {
		logger = slog.Default()
	}
	a := &API{finance: finance, logger: logger, writes: map[string]bool{}}
	a.server = mcp.NewServer(&mcp.Implementation{Name: "simply-finance", Version: "1"}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
	})
	a.server.AddReceivingMiddleware(a.observe)
	a.walletTools()
	a.categoryTools()
	a.recordTools()
	a.writeTools()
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
	resultRateLimited      = "rate_limited"
	resultUnknownTool      = "unknown_tool"

	toolCallMethod = "tools/call"
	unknownTool    = "unknown"
)

var errAbandoned = &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "The client disconnected before the tool started."}

var (
	errUnexpected      = errors.New("Something went wrong on the server. Try again.")
	errUnexpectedWrite = errors.New("Something went wrong on the server. Try again with the same request_id and exactly the same arguments.")
)

func (a *API) unexpected(tool string) error {
	if a.writes[tool] {
		return errUnexpectedWrite
	}
	return errUnexpected
}

var openWorld = false

func addReadTool[In, Out any](a *API, name, description string, run func(context.Context, In) (Out, error)) {
	tool := &mcp.Tool{Name: name, Description: description, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &openWorld}}
	addTool(a, tool, func(ctx context.Context, _ auth.TokenClient, in In) (Out, error) { return run(ctx, in) }, nil)
}

func addWriteTool[In, Out any](a *API, name, description string, destructive bool, inputs map[string]string, run func(context.Context, string, In) (Out, error)) {
	tool := &mcp.Tool{Name: name, Description: description, Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive, IdempotentHint: true, OpenWorldHint: &openWorld}}
	addTool(a, tool, func(ctx context.Context, client auth.TokenClient, in In) (Out, error) {
		if e := client.TakeWrite(); e != nil {
			var none Out
			return none, e
		}
		return run(ctx, client.Member.ID, in)
	}, inputs)
}

func addTool[In, Out any](a *API, tool *mcp.Tool, run func(context.Context, auth.TokenClient, In) (Out, error), inputs map[string]string) {
	a.writes[tool.Name] = !tool.Annotations.ReadOnlyHint
	mcp.AddTool(a.server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		current := ctx.Value(callKey{}).(*call)
		out, e := run(ctx, current.caller.Client, in)
		if e == nil {
			current.result = resultOK
			return nil, out, nil
		}
		current.result, e = describe(e, inputs)
		if current.result == resultInternal {
			a.logger.Error("mcp tool failed", "tool", tool.Name, "error_type", fmt.Sprintf("%T", e), "request_id", current.caller.RequestID)
			e = a.unexpected(tool.Name)
		}
		return nil, out, e
	})
}

func describe(e error, inputs map[string]string) (result string, shown error) {
	var limited *auth.RateLimited
	if errors.As(e, &limited) {
		return resultRateLimited, fmt.Errorf("This token used up its write calls for the hour. Try again in %d seconds with the same request_id.", limited.Seconds())
	}
	known, ok := ledger.AsError(e)
	if !ok {
		return resultInternal, e
	}
	text, field := known.Message, known.Field
	if known.Code == ledger.CodeIdempotencyKeyReused {
		field = "request_id"
		text = "This request_id was already used with different arguments. To retry, repeat the first call's exact arguments. Use a new UUID only for a different expense, transfer, or correction."
	}
	if input := inputs[field]; input != "" {
		text = input + ": " + text
	}
	var ambiguous *ledger.AmbiguousName
	if errors.As(e, &ambiguous) {
		matches, e := json.Marshal(ambiguous.Matches)
		if e != nil {
			return resultInternal, e
		}
		text += " Matches: " + string(matches)
	}
	return known.Code, errors.New(text)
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
				result, e = nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: a.unexpected(toolName(request)).Error()}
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
			e = &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: a.unexpected(toolName(request)).Error()}
		}
		return result, e
	}
}

func toolName(request mcp.Request) string {
	if toolCall, ok := request.(*mcp.CallToolRequest); ok {
		return toolCall.Params.Name
	}
	return ""
}

func (a *API) logCall(current *call, request mcp.Request) {
	toolCall, ok := request.(*mcp.CallToolRequest)
	if !ok {
		return
	}
	tool, result := toolCall.Params.Name, current.result
	if _, known := a.writes[tool]; !known {
		tool, result = unknownTool, resultUnknownTool
	} else if result == "" {
		result = resultInvalidArguments
	}
	a.logLine(current, tool, result)
}

func (a *API) logLine(current *call, tool, result string) {
	a.logger.Info("mcp tool call", "token", current.caller.Client.Name, "tool", tool, "result", result, "request_id", current.caller.RequestID)
}
