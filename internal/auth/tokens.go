package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"simply-finance/internal/ledger"
)

const (
	tokenPrefix    = "sfmcp_"
	tokenLength    = len(tokenPrefix) + 2*sha256.Size
	maxTokens      = 100
	callsPerMinute = 60
	writesPerHour  = 30

	TokenLifetime = 180 * 24 * time.Hour
)

var tokenName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

type Token struct {
	name    string
	hash    [sha256.Size]byte
	email   string
	expires time.Time
}

type TokenClient struct {
	Name   string
	Member ledger.User
	writes *allowance
}

func (c TokenClient) TakeWrite() error { return c.writes.take() }

type tokenEntry struct {
	Name      string    `json:"name"`
	Email     string    `json:"email"`
	SHA256    string    `json:"sha256"`
	ExpiresAt time.Time `json:"expires_at"`
}

func IssueToken(random io.Reader, now time.Time, name, email string) (secret, entry string, err error) {
	if !tokenName.MatchString(name) {
		return "", "", errors.New("the token name must be 1 to 64 letters, digits, dots, dashes, or underscores, starting with a letter or digit")
	}
	email, err = ledger.NormalizeEmail(email)
	if err != nil {
		return "", "", errors.New("the email must be a household member's email address")
	}
	var raw [32]byte
	if _, err = io.ReadFull(random, raw[:]); err != nil {
		return "", "", fmt.Errorf("read randomness: %w", err)
	}
	secret = tokenPrefix + hex.EncodeToString(raw[:])
	encoded, err := json.Marshal(tokenEntry{Name: name, Email: email, SHA256: digest(secret), ExpiresAt: now.Add(TokenLifetime).UTC().Truncate(time.Second)})
	if err != nil {
		return "", "", err
	}
	return secret, string(encoded), nil
}

func ParseTokens(raw string) ([]Token, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	malformed := errors.New("MCP_TOKENS_JSON must be a JSON array of the entries printed by mcp-token, on one line and without surrounding quotes")
	if raw[0] != '[' {
		return nil, malformed
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	var entries []tokenEntry
	if decoder.Decode(&entries) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return nil, malformed
	}
	if len(entries) > maxTokens {
		return nil, fmt.Errorf("MCP_TOKENS_JSON must hold at most %d entries", maxTokens)
	}
	tokens := make([]Token, 0, len(entries))
	names, hashes := map[string]bool{}, map[[sha256.Size]byte]bool{}
	for i, entry := range entries {
		token, err := entry.token()
		if err != nil {
			return nil, fmt.Errorf("MCP_TOKENS_JSON entry %d %w", i+1, err)
		}
		name := strings.ToLower(token.name)
		if names[name] || hashes[token.hash] {
			return nil, fmt.Errorf("MCP_TOKENS_JSON entry %d repeats the name or hash of an earlier entry", i+1)
		}
		names[name], hashes[token.hash] = true, true
		tokens = append(tokens, token)
	}
	return tokens, nil
}

func (e tokenEntry) token() (Token, error) {
	token := Token{name: e.Name, expires: e.ExpiresAt}
	if !tokenName.MatchString(e.Name) {
		return Token{}, errors.New("has an invalid name")
	}
	email, err := ledger.NormalizeEmail(e.Email)
	if err != nil {
		return Token{}, errors.New("has an invalid email")
	}
	token.email = email
	hash, err := hex.DecodeString(e.SHA256)
	if err != nil || len(hash) != sha256.Size || e.SHA256 != strings.ToLower(e.SHA256) {
		return Token{}, errors.New("has an invalid sha256")
	}
	copy(token.hash[:], hash)
	if e.ExpiresAt.IsZero() {
		return Token{}, errors.New("has no expires_at")
	}
	return token, nil
}

func (s *Service) HasTokens() bool { return len(s.tokens) > 0 }

type DeadToken struct{ Name, Reason string }

func (s *Service) DeadTokens() []DeadToken {
	var dead []DeadToken
	for _, token := range s.tokens {
		if reason := s.deadReason(token); reason != "" {
			dead = append(dead, DeadToken{Name: token.name, Reason: reason})
		}
	}
	return dead
}

func (s *Service) deadReason(token Token) string {
	if !s.now().Before(token.expires) {
		return "expired"
	}
	if _, allowed := s.users[token.email]; !allowed {
		return "member_not_allowed"
	}
	return ""
}

func (s *Service) AuthenticateToken(ctx context.Context, secret string) (TokenClient, error) {
	if len(secret) != tokenLength || !strings.HasPrefix(secret, tokenPrefix) {
		return TokenClient{}, ledger.ErrUnauthorized
	}
	hash := sha256.Sum256([]byte(secret))
	matched := -1
	for i := range s.tokens {
		if subtle.ConstantTimeCompare(hash[:], s.tokens[i].hash[:]) == 1 {
			matched = i
		}
	}
	if matched < 0 {
		return TokenClient{}, ledger.ErrUnauthorized
	}
	token := s.tokens[matched]
	if s.deadReason(token) != "" {
		return TokenClient{}, ledger.ErrUnauthorized
	}
	client := TokenClient{Name: token.name, writes: s.writes[matched]}
	if err := s.calls[matched].take(); err != nil {
		return client, err
	}
	member, err := s.store.EnsureUser(ctx, token.email, s.users[token.email].Name)
	if err != nil {
		return client, err
	}
	client.Member = member
	return client, nil
}
