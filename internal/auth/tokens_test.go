package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"simply-finance/internal/ledger"
)

var tokenEpoch = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

type profileStore struct {
	Store
	created atomic.Int64
}

func (p *profileStore) ReconcileSessions(context.Context, map[string]string) error { return nil }
func (p *profileStore) EnsureUser(_ context.Context, email, name string) (ledger.User, error) {
	p.created.Add(1)
	return ledger.User{ID: "id-" + email, Email: email, Name: name}, nil
}

func issue(t *testing.T, seed byte, name, email string) (string, string) {
	t.Helper()
	secret, entry, e := IssueToken(bytes.NewReader(bytes.Repeat([]byte{seed}, 32)), tokenEpoch, name, email)
	if e != nil {
		t.Fatal(e)
	}
	return secret, entry
}

func tokenService(t *testing.T, now func() time.Time, entries ...string) (*Service, *profileStore) {
	t.Helper()
	tokens, e := ParseTokens("[" + strings.Join(entries, ",") + "]")
	if e != nil {
		t.Fatal(e)
	}
	hash, e := bcrypt.GenerateFromPassword([]byte("correct horse battery"), 10)
	if e != nil {
		t.Fatal(e)
	}
	store := &profileStore{}
	s, e := New(context.Background(), store, Config{Users: []Credential{{Email: "member@example.test", PasswordHash: string(hash), Name: "Member"}}, Tokens: tokens, Now: now})
	if e != nil {
		t.Fatal(e)
	}
	return s, store
}

func TestIssueTokenUsesAllTheRandomnessAndStoresOnlyTheHash(t *testing.T) {
	secret, entry := issue(t, 0xab, "laptop", " Member@Example.test ")
	if secret != "sfmcp_"+strings.Repeat("ab", 32) {
		t.Fatalf("token %q", secret)
	}
	var fields map[string]string
	if e := json.Unmarshal([]byte(entry), &fields); e != nil {
		t.Fatal(e)
	}
	want := map[string]string{"name": "laptop", "email": "member@example.test", "sha256": digest(secret), "expires_at": "2026-08-28T12:00:00Z"}
	if len(fields) != len(want) {
		t.Fatalf("entry %s", entry)
	}
	for k, v := range want {
		if fields[k] != v {
			t.Errorf("%s = %q, want %q", k, fields[k], v)
		}
	}
	if strings.Contains(entry, secret) || strings.Contains(entry, strings.TrimPrefix(secret, "sfmcp_")) || strings.ContainsAny(entry, "\n\r") {
		t.Fatalf("entry %q", entry)
	}
}

func TestIssueTokenRefusesShortRandomnessAndInvalidInput(t *testing.T) {
	if _, _, e := IssueToken(bytes.NewReader(make([]byte, 31)), tokenEpoch, "laptop", "member@example.test"); !errors.Is(e, io.ErrUnexpectedEOF) {
		t.Fatalf("short randomness: %v", e)
	}
	for _, in := range [][2]string{{"", "member@example.test"}, {"two words", "member@example.test"}, {"line\nbreak", "member@example.test"}, {strings.Repeat("n", 65), "member@example.test"}, {"laptop", ""}, {"laptop", "not-an-email"}} {
		if secret, entry, e := IssueToken(bytes.NewReader(make([]byte, 32)), tokenEpoch, in[0], in[1]); e == nil || secret != "" || entry != "" {
			t.Errorf("accepted %q", in)
		}
	}
}

func TestParseTokensRefusesMalformedAndDuplicateEntriesWithoutEchoingThem(t *testing.T) {
	_, a := issue(t, 1, "laptop", "member@example.test")
	_, b := issue(t, 2, "phone", "member@example.test")
	edit := func(entry, key string, value any) string {
		var fields map[string]any
		if e := json.Unmarshal([]byte(entry), &fields); e != nil {
			t.Fatal(e)
		}
		if value == nil {
			delete(fields, key)
		} else {
			fields[key] = value
		}
		raw, _ := json.Marshal(fields)
		return string(raw)
	}
	for _, raw := range []string{"", "  ", "[]"} {
		if tokens, e := ParseTokens(raw); e != nil || len(tokens) != 0 {
			t.Errorf("%q: %d %v", raw, len(tokens), e)
		}
	}
	if tokens, e := ParseTokens("[" + a + "," + b + "]"); e != nil || len(tokens) != 2 {
		t.Fatal(len(tokens), e)
	}
	for name, raw := range map[string]string{
		"not json":      "leakme",
		"null":          "null",
		"object":        a,
		"quoted":        "'[" + a + "]'",
		"null entry":    "[null]",
		"trailing data": "[" + a + "] leakme",
		"unknown field": "[" + edit(a, "leakme", "leakme") + "]",
		"wrong type":    "[" + edit(a, "name", 7) + "]",
		"no name":       "[" + edit(a, "name", nil) + "]",
		"bad name":      "[" + edit(a, "name", "leakme leakme") + "]",
		"no email":      "[" + edit(a, "email", nil) + "]",
		"bad email":     "[" + edit(a, "email", "leakme") + "]",
		"no hash":       "[" + edit(a, "sha256", nil) + "]",
		"short hash":    "[" + edit(a, "sha256", "abcd") + "]",
		"token as hash": "[" + edit(a, "sha256", "sfmcp_"+strings.Repeat("ab", 32)) + "]",
		"no expiry":     "[" + edit(a, "expires_at", nil) + "]",
		"bad expiry":    "[" + edit(a, "expires_at", "leakme") + "]",
		"same name":     "[" + a + "," + edit(b, "name", "laptop") + "]",
		"name by case":  "[" + a + "," + edit(b, "name", "LapTop") + "]",
		"same hash":     "[" + a + "," + edit(a, "name", "phone") + "]",
		"hash by case":  "[" + a + "," + edit(edit(a, "name", "phone"), "sha256", strings.ToUpper(digest("sfmcp_"+strings.Repeat("01", 32)))) + "]",
		"too many":      "[" + strings.Repeat(a+",", 100) + a + "]",
	} {
		tokens, e := ParseTokens(raw)
		if e == nil || tokens != nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		for _, private := range []string{"leakme", "laptop", "LapTop", "member@example.test", digest("sfmcp_" + strings.Repeat("01", 32)), "2026-08-28", "sfmcp_"} {
			if strings.Contains(e.Error(), private) {
				t.Errorf("%s: error echoes %q: %v", name, private, e)
			}
		}
		if !strings.Contains(e.Error(), "MCP_TOKENS_JSON") {
			t.Errorf("%s: error does not name the setting: %v", name, e)
		}
	}
}

func TestAuthenticateTokenChecksTheHashThenExpiryThenTheAllowedEmail(t *testing.T) {
	now := tokenEpoch
	first, a := issue(t, 1, "laptop", "member@example.test")
	last, b := issue(t, 2, "phone", "member@example.test")
	removed, c := issue(t, 3, "old", "removed@example.test")
	s, store := tokenService(t, func() time.Time { return now }, a, c, b)
	for secret, name := range map[string]string{first: "laptop", last: "phone"} {
		client, e := s.AuthenticateToken(context.Background(), secret)
		if e != nil || client.Name != name || client.Member.ID != "id-member@example.test" || client.Member.Name != "Member" {
			t.Fatalf("%s: %+v %v", name, client, e)
		}
	}
	for name, secret := range map[string]string{
		"empty": "", "prefix only": "sfmcp_", "unknown": "sfmcp_" + strings.Repeat("ff", 32),
		"no prefix": strings.TrimPrefix(first, "sfmcp_"), "hash": digest(first), "upper case": strings.ToUpper(first),
		"longer": first + "0", "shorter": first[:len(first)-1], "spaced": " " + first, "removed member": removed,
	} {
		if client, e := s.AuthenticateToken(context.Background(), secret); e != ledger.ErrUnauthorized || client != (TokenClient{}) {
			t.Errorf("%s: %+v %v", name, client, e)
		}
	}
	now = tokenEpoch.Add(180*24*time.Hour - time.Second)
	if _, e := s.AuthenticateToken(context.Background(), first); e != nil {
		t.Fatal("refused before the expiry", e)
	}
	now = now.Add(time.Second)
	if _, e := s.AuthenticateToken(context.Background(), first); e != ledger.ErrUnauthorized {
		t.Fatal("accepted at the expiry", e)
	}
	if store.created.Load() != 3 {
		t.Fatalf("looked up %d profiles; a refused token must not reach storage", store.created.Load())
	}
}

func TestEachTokenGetsSixtyCallsInAnyMinute(t *testing.T) {
	now := tokenEpoch
	laptop, a := issue(t, 1, "laptop", "member@example.test")
	phone, b := issue(t, 2, "phone", "member@example.test")
	s, _ := tokenService(t, func() time.Time { return now }, a, b)
	call := func(secret string) time.Duration {
		t.Helper()
		client, e := s.AuthenticateToken(context.Background(), secret)
		var limited *RateLimited
		if errors.As(e, &limited) {
			if client.Name == "" {
				t.Fatal("a throttled call must still name its token for the log")
			}
			return limited.Wait
		}
		if e != nil {
			t.Fatal(e)
		}
		return 0
	}
	for range 500 {
		s.AuthenticateToken(context.Background(), "sfmcp_"+strings.Repeat("ff", 32))
	}
	for i := range 60 {
		if wait := call(laptop); wait != 0 {
			t.Fatalf("call %d waits %s", i+1, wait)
		}
		now = now.Add(500 * time.Millisecond)
	}
	if wait := call(laptop); wait != 30*time.Second {
		t.Fatalf("call 61 waits %s", wait)
	}
	if wait := call(phone); wait != 0 {
		t.Fatal("one token used another's allowance")
	}
	now = now.Add(30*time.Second - time.Nanosecond)
	if wait := call(laptop); wait != time.Nanosecond {
		t.Fatalf("early retry waits %s", wait)
	}
	now = now.Add(time.Nanosecond)
	if wait := call(laptop); wait != 0 {
		t.Fatalf("a refused call must not extend the wait; got %s", wait)
	}
	if wait := call(laptop); wait != 500*time.Millisecond {
		t.Fatalf("second call after the wait waits %s", wait)
	}
}

func TestEachTokenGetsThirtyWritesInAnyHourBesideItsCalls(t *testing.T) {
	now := tokenEpoch
	laptop, a := issue(t, 1, "laptop", "member@example.test")
	phone, b := issue(t, 2, "phone", "member@example.test")
	s, _ := tokenService(t, func() time.Time { return now }, a, b)
	write := func(secret string) time.Duration {
		t.Helper()
		client, e := s.AuthenticateToken(context.Background(), secret)
		if e != nil {
			t.Fatal(e)
		}
		var limited *RateLimited
		if e = client.TakeWrite(); errors.As(e, &limited) {
			return limited.Wait
		}
		if e != nil {
			t.Fatal(e)
		}
		return 0
	}
	for i := range 30 {
		if wait := write(laptop); wait != 0 {
			t.Fatalf("write %d waits %s", i+1, wait)
		}
		now = now.Add(time.Minute)
	}
	if wait := write(laptop); wait != 30*time.Minute {
		t.Fatalf("write 31 waits %s", wait)
	}
	if wait := write(phone); wait != 0 {
		t.Fatal("one token used another's writes")
	}
	now = now.Add(30 * time.Minute)
	if wait := write(laptop); wait != 0 {
		t.Fatalf("a refused write must not extend the wait; got %s", wait)
	}
	if wait := write(laptop); wait != time.Minute {
		t.Fatalf("second write after the wait waits %s", wait)
	}
}

func TestParallelCallsCannotExceedTheAllowance(t *testing.T) {
	secret, entry := issue(t, 1, "laptop", "member@example.test")
	s, _ := tokenService(t, func() time.Time { return tokenEpoch }, entry)
	var accepted atomic.Int64
	var wg sync.WaitGroup
	for range 200 {
		wg.Go(func() {
			if _, e := s.AuthenticateToken(context.Background(), secret); e == nil {
				accepted.Add(1)
			}
		})
	}
	wg.Wait()
	if accepted.Load() != 60 {
		t.Fatal(fmt.Sprint(accepted.Load(), " calls accepted"))
	}
}

func TestDeadTokensNamesTheTokensThatCannotAuthenticate(t *testing.T) {
	_, a := issue(t, 1, "laptop", "member@example.test")
	_, b := issue(t, 2, "typo", "membre@example.test")
	now := tokenEpoch
	s, _ := tokenService(t, func() time.Time { return now }, a, b)
	if got, want := s.DeadTokens(), []DeadToken{{"typo", "member_not_allowed"}}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	now = now.Add(TokenLifetime)
	if got, want := s.DeadTokens(), []DeadToken{{"laptop", "expired"}, {"typo", "expired"}}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
