package gateway

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

type fakeQuerier struct {
	query string
	args  []any
	tag   pgconn.CommandTag
	err   error
}

func (f *fakeQuerier) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	f.query = query
	f.args = append([]any(nil), args...)
	return f.tag, f.err
}

func TestPostgresNonceClaimsClaim(t *testing.T) {
	tests := []struct {
		name string
		tag  pgconn.CommandTag
		want bool
	}{
		{name: "new claim", tag: pgconn.NewCommandTag("INSERT 0 1"), want: true},
		{name: "duplicate", tag: pgconn.NewCommandTag("INSERT 0 0"), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQuerier{tag: tt.tag}
			claims := NewPostgresNonceClaims(q)

			got, err := claims.Claim(context.Background(), "0xPaYeR", "Nonce-123")
			if err != nil {
				t.Fatalf("Claim() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("Claim() = %v, want %v", got, tt.want)
			}
			assertSQLAndArgs(t, q, claimNonceSQL, "0xpayer", "nonce-123")
			if !strings.Contains(strings.ToUpper(q.query), "ON CONFLICT (PAYER, NONCE) DO NOTHING") {
				t.Fatalf("Claim() SQL lacks conflict-safe insert: %q", q.query)
			}
		})
	}
}

func TestPostgresNonceClaimsClaimError(t *testing.T) {
	wantErr := errors.New("database unavailable")
	q := &fakeQuerier{err: wantErr}
	claims := NewPostgresNonceClaims(q)

	got, err := claims.Claim(context.Background(), "0xPayer", "nonce-123")
	if got {
		t.Fatal("Claim() = true on error, want false")
	}
	if !errors.Is(err, wantErr) {
		t.Fatalf("Claim() error = %v, want wrapped %v", err, wantErr)
	}
	assertSQLAndArgs(t, q, claimNonceSQL, "0xpayer", "nonce-123")
}

func TestPostgresNonceClaimsRelease(t *testing.T) {
	q := &fakeQuerier{tag: pgconn.NewCommandTag("DELETE 1")}
	claims := NewPostgresNonceClaims(q)

	if err := claims.Release(context.Background(), "0xPayer", "nonce-123"); err != nil {
		t.Fatalf("Release() error = %v", err)
	}
	assertSQLAndArgs(t, q, releaseNonceSQL, "0xpayer", "nonce-123")
}

func TestPostgresNonceClaimsReleaseError(t *testing.T) {
	wantErr := errors.New("database unavailable")
	q := &fakeQuerier{err: wantErr}
	claims := NewPostgresNonceClaims(q)

	err := claims.Release(context.Background(), "0xPayer", "nonce-123")
	if !errors.Is(err, wantErr) {
		t.Fatalf("Release() error = %v, want wrapped %v", err, wantErr)
	}
	assertSQLAndArgs(t, q, releaseNonceSQL, "0xpayer", "nonce-123")
}

func assertSQLAndArgs(t *testing.T, q *fakeQuerier, wantSQL string, wantArgs ...any) {
	t.Helper()
	if strings.TrimSpace(q.query) != strings.TrimSpace(wantSQL) {
		t.Fatalf("SQL = %q, want %q", q.query, wantSQL)
	}
	if len(q.args) != len(wantArgs) {
		t.Fatalf("args = %#v, want %#v", q.args, wantArgs)
	}
	for i := range wantArgs {
		if q.args[i] != wantArgs[i] {
			t.Fatalf("args[%d] = %#v, want %#v", i, q.args[i], wantArgs[i])
		}
	}
}
