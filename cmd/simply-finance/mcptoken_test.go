package main

import (
	"path/filepath"
	"strings"
	"testing"

	"simply-finance/internal/auth"
)

func TestMCPTokenPrintsTheTokenOnceWithARawEnvFileLine(t *testing.T) {
	t.Setenv("AUTH_USERS_JSON", "not needed to issue a token")
	first, err := execute("mcp-token", "--name", "laptop", "--email", "member@example.test")
	if err != nil {
		t.Fatal(err)
	}
	second, err := execute("mcp-token", "--name", "laptop", "--email", "member@example.test")
	if err != nil {
		t.Fatal(err)
	}
	read := func(output string) (secret, setting string) {
		for line := range strings.Lines(output) {
			line = strings.TrimSuffix(line, "\n")
			if strings.HasPrefix(line, "sfmcp_") {
				secret = line
			}
			if value, ok := strings.CutPrefix(line, "MCP_TOKENS_JSON="); ok {
				setting = value
			}
		}
		return secret, setting
	}
	secret, setting := read(first)
	if len(secret) != len("sfmcp_")+64 || strings.Count(first, secret) != 1 {
		t.Fatalf("output %q", first)
	}
	if tokens, err := auth.ParseTokens(setting); err != nil || len(tokens) != 1 {
		t.Fatalf("setting %q: %v", setting, err)
	}
	if other, _ := read(second); other == secret {
		t.Fatal("two runs issued the same token")
	}
	for _, args := range [][]string{{"mcp-token"}, {"mcp-token", "--name", "laptop"}, {"mcp-token", "--email", "member@example.test"}, {"mcp-token", "--name", "two words", "--email", "member@example.test"}, {"mcp-token", "extra", "--name", "laptop", "--email", "member@example.test"}} {
		if output, err := execute(args...); err == nil || strings.Contains(output, "sfmcp_") {
			t.Errorf("accepted %v: %s", args, output)
		}
	}
}

func TestServeRefusesMalformedMCPTokensWithoutEchoingThem(t *testing.T) {
	t.Setenv("AUTH_USERS_JSON", "[]")
	t.Setenv("MCP_TOKENS_JSON", `[{"name":"leakme"}]`)
	_, err := execute("serve", "--database", filepath.Join(t.TempDir(), "missing.sqlite"))
	if err == nil || !strings.Contains(err.Error(), "MCP_TOKENS_JSON") || strings.Contains(err.Error(), "leakme") {
		t.Fatal(err)
	}
}
