package sqlite_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestEnsureUserReadsAnExistingMemberWhileAnotherConnectionWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "finance.sqlite")
	s, e := openPrepared(t, path, time.Now)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	want := user(t, s)
	other, e := rawDB(t, path).Conn(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer other.Close()
	if _, e = other.ExecContext(ctx, `BEGIN IMMEDIATE`); e != nil {
		t.Fatal(e)
	}
	defer other.ExecContext(ctx, `ROLLBACK`)
	short, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	if got, e := s.EnsureUser(short, want.Email, want.Name); e != nil || got != want {
		t.Fatalf("got %+v, %v", got, e)
	}
}
