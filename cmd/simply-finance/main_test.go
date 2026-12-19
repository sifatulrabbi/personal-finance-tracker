package main

import (
	"bytes"
	"context"
	"database/sql"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"simply-finance/internal/apptest"
	"simply-finance/internal/sqlite"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func execute(args ...string) (string, error) {
	cmd := newCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestExplicitCommandsAndHelp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "finance.sqlite")
	t.Setenv("DATABASE_PATH", path)
	t.Setenv("AUTH_USERS_JSON", "not needed for database commands")
	for _, args := range [][]string{nil, {"--help"}, {"migrate", "--help"}, {"seed", "--help"}, {"serve", "--help"}, {"backup", "--help"}, {"backup-agent", "--help"}, {"verify-backup", "--help"}} {
		if _, err := execute(args...); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("help touched database", err)
	}
	for _, args := range [][]string{{"unknown"}, {"migrate", "extra"}, {"seed", "--unknown"}, {"seed"}} {
		if _, err := execute(args...); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("seed created database", err)
	}
	if _, err := execute("migrate"); err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s := apptest.Wrap(store, time.Now)
	categories, err := s.Categories(context.Background())
	if err != nil || len(categories) != 2 {
		t.Fatal(categories, err)
	}
	for _, name := range []string{"seed", "migrate", "seed"} {
		if _, err := execute(name); err != nil {
			t.Fatal(err)
		}
	}
	categories, err = s.Categories(context.Background())
	if err != nil || len(categories) != 11 {
		t.Fatal(categories, err)
	}
}

func TestBackupCommandCreatesRestorableSnapshotWithoutAuthentication(t *testing.T) {
	dir := t.TempDir()
	database := filepath.Join(dir, "finance.sqlite")
	destination := filepath.Join(dir, "backups")
	if err := os.Mkdir(destination, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := execute("migrate", "--database", database); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AUTH_USERS_JSON", "invalid and intentionally unused")
	output, err := execute("backup", "--database", database, "--destination", destination)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, "backup completed path=") {
		t.Fatalf("output = %q", output)
	}
	entries, err := os.ReadDir(destination)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".sqlite") {
			snapshot = filepath.Join(destination, entry.Name())
		}
	}
	if snapshot == "" {
		t.Fatal("backup command did not publish a snapshot")
	}
	s, err := sqlite.Open(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err = execute("verify-backup", "--database", snapshot); err != nil {
		t.Fatal(err)
	}
	corrupt := filepath.Join(dir, "corrupt.sqlite")
	if err = os.WriteFile(corrupt, []byte("not sqlite"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = execute("verify-backup", "--database", corrupt); err == nil {
		t.Fatal("verified a corrupt backup")
	}
	// Regression: verify-backup checked only SQLite pages, so a snapshot whose cached balance
	// disagreed with its wallet entries passed a restore drill.
	s.Close()
	raw, err := sql.Open("sqlite", snapshot)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`INSERT INTO wallets(id,name,type,currency,details,credit_limit,balance_minor) VALUES('w','Cash','physical','BDT','',0,100)`)
	raw.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = execute("verify-backup", "--database", snapshot); err == nil || !strings.Contains(err.Error(), "derived state") {
		t.Fatalf("verified a backup whose cached balances disagree with its entries: %v", err)
	}
}

func TestDatabaseFlagOverridesEnvironment(t *testing.T) {
	dir := t.TempDir()
	ignored := filepath.Join(dir, "ignored.sqlite")
	selected := filepath.Join(dir, "selected.sqlite")
	t.Setenv("DATABASE_PATH", ignored)
	if _, err := execute("migrate", "--database", selected); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ignored); !os.IsNotExist(err) {
		t.Fatal("used environment instead of flag")
	}
}

func TestServeDoesNotPrepareDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE marker(value TEXT)`); err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("test-household-password"), 10)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AUTH_USERS_JSON", `[{"email":"test@example.test","password_hash":"`+string(hash)+`"}]`)
	t.Setenv("APP_ORIGIN", "https://finance.example.test")
	t.Setenv("ALLOW_INSECURE_COOKIES", "false")
	if _, err = execute("serve", "--database", path); err == nil {
		t.Fatal("expected unavailable application tables")
	}
	if !strings.Contains(err.Error(), "explicit migrate") {
		t.Fatal("misleading startup error", err)
	}
	var count int
	if err = db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name IN ('schema_migrations','categories')`).Scan(&count); err != nil || count != 0 {
		t.Fatal("serve prepared schema", count, err)
	}
}

func TestServeRejectsMalformedTrustedProxies(t *testing.T) {
	t.Setenv("AUTH_USERS_JSON", `[]`)
	t.Setenv("TRUSTED_PROXY_CIDRS", "10.0.0.0/8,proxy.local")
	_, err := execute("serve", "--database", filepath.Join(t.TempDir(), "unused.sqlite"))
	if err == nil || !strings.Contains(err.Error(), "TRUSTED_PROXY_CIDRS") {
		t.Fatalf("want a TRUSTED_PROXY_CIDRS error, got %v", err)
	}
}

func TestServeWarnsWhenHTTPSVisitorsShareOneLoginLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "finance.sqlite")
	if _, err := execute("migrate", "--database", path); err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("test-household-password"), 10)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AUTH_USERS_JSON", `[{"email":"test@example.test","password_hash":"`+string(hash)+`"}]`)
	t.Setenv("LISTEN_ADDR", "127.0.0.1:-1")
	for _, tc := range []struct {
		name, origin, insecureCookies, proxies string
		warned                                 bool
	}{
		{"HTTPS without a trusted proxy", "https://finance.example.test", "false", "", true},
		{"HTTPS with a trusted proxy", "https://finance.example.test", "false", "192.0.2.1", false},
		{"HTTP without a trusted proxy", "http://localhost:47831", "true", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("APP_ORIGIN", tc.origin)
			t.Setenv("ALLOW_INSECURE_COOKIES", tc.insecureCookies)
			t.Setenv("TRUSTED_PROXY_CIDRS", tc.proxies)
			logs := captureLogs(t)
			_, err := execute("serve", "--database", path)
			if err == nil || !strings.Contains(err.Error(), "listen tcp") {
				t.Fatalf("serve did not reach listening: %v", err)
			}
			warned := strings.Contains(logs.String(), "level=WARN")
			if warned != tc.warned {
				t.Fatalf("warned = %v, want %v: %s", warned, tc.warned, logs)
			}
			if warned && (!strings.Contains(logs.String(), "TRUSTED_PROXY_CIDRS") || !strings.Contains(logs.String(), "share one login limit")) {
				t.Fatalf("the warning must name the setting and the consequence: %s", logs)
			}
		})
	}
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	logger, output, flags := slog.Default(), log.Writer(), log.Flags()
	t.Cleanup(func() {
		slog.SetDefault(logger)
		log.SetOutput(output)
		log.SetFlags(flags)
	})
	var logs bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	return &logs
}

func TestHashPasswordCommand(t *testing.T) {
	for _, password := range []string{"short", strings.Repeat("x", 73), "test-household-password\n"} {
		cmd := newCommand()
		cmd.SetArgs([]string{"hash-password"})
		cmd.SetIn(strings.NewReader(password))
		var out bytes.Buffer
		cmd.SetOut(&out)
		err := cmd.Execute()
		if password != "test-household-password\n" {
			if err == nil {
				t.Fatal("accepted invalid password")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if err = bcrypt.CompareHashAndPassword([]byte(strings.TrimSpace(out.String())), []byte("test-household-password")); err != nil {
			t.Fatal(err)
		}
	}
}
