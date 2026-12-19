package mcpapi

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"simply-finance/internal/auth"
)

type lineLog struct {
	mu    sync.Mutex
	b     bytes.Buffer
	lines chan struct{}
}

func (l *lineLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if bytes.Contains(p, []byte("mcp tool call")) {
		l.lines <- struct{}{}
	}
	return l.b.Write(p)
}

func (l *lineLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func abandonable(a *API, ctx context.Context, tool string) {
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/mcp", nil)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	a.Serve(httptest.NewRecorder(), r, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+tool+`"}}`), Caller{Client: auth.TokenClient{Name: "laptop"}, RequestID: "request"})
}

func TestACallAbandonedWhileItsToolRunsLogsOnlyTheToolsRealResult(t *testing.T) {
	log := &lineLog{lines: make(chan struct{}, 8)}
	a := New(nil, slog.New(slog.NewJSONHandler(log, nil)))
	started, release := make(chan struct{}), make(chan struct{})
	addReadTool(a, "slow", "", func(context.Context, struct{}) (struct{}, error) {
		close(started)
		<-release
		return struct{}{}, nil
	})
	ctx, abandon := context.WithCancel(t.Context())
	served := make(chan struct{})
	go func() { defer close(served); abandonable(a, ctx, "slow") }()
	<-started
	abandon()
	select {
	case <-served:
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	<-served
	<-log.lines
	if got := log.String(); strings.Count(got, "mcp tool call") != 1 || !strings.Contains(got, `"tool":"slow","result":"ok"`) {
		t.Fatal(got)
	}
}

func TestACallAbandonedBeforeItsToolStartsNeverRunsIt(t *testing.T) {
	log := &lineLog{lines: make(chan struct{}, 8)}
	a := New(nil, slog.New(slog.NewJSONHandler(log, nil)))
	addReadTool(a, "forbidden", "", func(context.Context, struct{}) (struct{}, error) {
		t.Error("the tool ran")
		return struct{}{}, nil
	})
	ctx, abandon := context.WithCancel(t.Context())
	abandon()
	abandonable(a, ctx, "forbidden")
	<-log.lines
	if got := log.String(); strings.Count(got, "mcp tool call") != 1 || !strings.Contains(got, `"result":"canceled"`) {
		t.Fatal(got)
	}
}

func TestACallAlreadyLoggedAsCanceledIsRefusedWhenItArrivesLate(t *testing.T) {
	log := &lineLog{lines: make(chan struct{}, 8)}
	a := New(nil, slog.New(slog.NewJSONHandler(log, nil)))
	current := &call{request: t.Context()}
	current.claimed.Store(true)
	late := a.observe(func(context.Context, string, mcp.Request) (mcp.Result, error) {
		t.Error("the tool ran")
		return nil, nil
	})
	request := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "list_wallets"}}
	if _, e := late(context.WithValue(t.Context(), callKey{}, current), toolCallMethod, request); e == nil {
		t.Error("a late call was answered")
	}
	if got := log.String(); got != "" {
		t.Error(got)
	}
}
