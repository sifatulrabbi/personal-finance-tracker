package httpapi

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"

	"simply-finance/internal/auth"
	"simply-finance/internal/ledger"
	"simply-finance/internal/mcpapi"
)

const mcpPath = "/mcp"

func isMCPPath(path string) bool { return path == mcpPath || strings.HasPrefix(path, mcpPath+"/") }

func (s *Server) withMCP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isMCPPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		securityHeaders(w)
		if r.URL.Path != mcpPath || s.mcp == nil || !s.auth.HasTokens() {
			writeError(w, errRouteNotFound)
			return
		}
		s.serveMCP(w, r)
	})
}

func (s *Server) serveMCP(w http.ResponseWriter, r *http.Request) {
	access := entry(r)
	access.route = mcpPath
	client, e := s.mcpClient(r)
	access.actorID = client.Member.ID
	var limited *auth.RateLimited
	switch {
	case errors.Is(e, ledger.ErrUnauthorized):
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, errInvalidToken)
		return
	case errors.As(e, &limited):
		s.logger.Warn("mcp request refused", "token", client.Name, "result", codeRateLimited, "request_id", access.requestID)
		retryAfter(w, limited)
		writeError(w, errTokenLimited)
		return
	case e != nil:
		writeError(w, e)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, errMethodNotAllowed)
		return
	}
	body, e := readObject(w, r)
	if e != nil {
		writeError(w, e)
		return
	}
	call := r.Clone(r.Context())
	call.Header.Del("Authorization")
	call.Header.Del("Cookie")
	call.Body, call.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	s.mcp.Serve(w, call, mcpapi.Caller{Client: client, RequestID: access.requestID})
}

func (s *Server) mcpClient(r *http.Request) (auth.TokenClient, error) {
	for _, origin := range r.Header.Values("Origin") {
		if origin != s.config.Origin {
			return auth.TokenClient{}, ledger.ErrUnauthorized
		}
	}
	authorization := r.Header.Values("Authorization")
	if len(authorization) != 1 {
		return auth.TokenClient{}, ledger.ErrUnauthorized
	}
	scheme, secret, found := strings.Cut(authorization[0], " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return auth.TokenClient{}, ledger.ErrUnauthorized
	}
	return s.auth.AuthenticateToken(r.Context(), secret)
}
