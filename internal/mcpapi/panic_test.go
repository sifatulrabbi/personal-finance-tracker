package mcpapi

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"simply-finance/internal/auth"
)

func TestAPanickingToolAnswersGenericallyAndKeepsTheServerRunning(t *testing.T) {
	var log strings.Builder
	a := New(nil, slog.New(slog.NewJSONHandler(&log, nil)))
	addReadTool(a, "explode", "", func(context.Context, struct{}) (struct{}, error) { panic("private value") })
	for range 2 {
		body := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"explode"}}`)
		r := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		w := httptest.NewRecorder()
		a.Serve(w, r, body, Caller{Client: auth.TokenClient{Name: "laptop"}, RequestID: "request"})
		if !strings.Contains(w.Body.String(), "Something went wrong on the server") || strings.Contains(w.Body.String()+log.String(), "private value") {
			t.Fatalf("%s\n%s", w.Body, log.String())
		}
	}
	if strings.Count(log.String(), "mcp tool call") != 2 || strings.Count(log.String(), `"msg":"mcp tool call","token":"laptop","tool":"explode","result":"internal","request_id":"request"`) != 2 {
		t.Fatal(log.String())
	}
}

func TestAPanickingWriteAsksForARetryWithTheSameRequestID(t *testing.T) {
	a := New(nil, slog.New(slog.DiscardHandler))
	addWriteTool(a, "explode", "", false, nil, func(context.Context, string, struct{}) (struct{}, error) { panic("private value") })
	r := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	w := httptest.NewRecorder()
	a.Serve(w, r, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"explode"}}`), Caller{})
	if !strings.Contains(w.Body.String(), "Try again with the same request_id and exactly the same arguments.") {
		t.Error(w.Body)
	}
}
